package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*storageLocationGrantResource)(nil)
	_ resource.ResourceWithImportState = (*storageLocationGrantResource)(nil)
)

// storageLocationPrivileges: the storage_location ladder of the service
// (portal_data/acl.py LADDERS).
var storageLocationPrivileges = []string{"CREATE EXTERNAL VOLUME"}

// NewStorageLocationGrantResource: cidp_storage_location_grant over GET/PUT
// /storage-locations/{name}/permissions (data.admin).
//
// One resource owns the privileges of one group on one storage location. The
// PUT replaces the location's whole grant set, so every write reads the set,
// changes only this group's rows, and sends the rest back as it was read,
// under If-Match.
func NewStorageLocationGrantResource() resource.Resource { return &storageLocationGrantResource{} }

type storageLocationGrantResource struct{ c *client.Client }

type storageLocationGrantModel struct {
	ID              types.String `tfsdk:"id"`
	StorageLocation types.String `tfsdk:"storage_location"`
	Group           types.String `tfsdk:"group"`
	Privileges      types.Set    `tfsdk:"privileges"`
}

func (r *storageLocationGrantResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_location_grant"
}

func (r *storageLocationGrantResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The privileges of one group on one storage location (needs `data.admin`). A workspace administrator " +
			"in a group that holds `CREATE EXTERNAL VOLUME` on a location may create external volumes over it. Authoritative for " +
			"that group on that location: privileges granted to it outside Terraform are removed on the next apply. Other groups' " +
			"grants are not touched. Revoking stops new external volumes; the volumes already made stay.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`storage_location/group`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"storage_location": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Name of the storage location. Changing it replaces the grant."},
			"group": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Group name (grants on a storage location go to groups, never to a person). Changing it replaces the grant.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 255)}},
			"privileges": schema.SetAttribute{
				Required: true, ElementType: types.StringType,
				MarkdownDescription: "Privileges, spelled as the service spells them. The only one is `CREATE EXTERNAL VOLUME`.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf(storageLocationPrivileges...)),
				},
			},
		},
	}
}

func (r *storageLocationGrantResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *storageLocationGrantModel) what() string {
	return "privileges of " + m.Group.ValueString() + " on storage location " + m.StorageLocation.ValueString()
}

// groupPrivileges returns the group's privileges in a grant set.
func groupPrivileges(p *client.StorageLocationPermissions, group string) []string {
	set := map[string]bool{}
	for _, g := range p.Grants {
		if g.Group == group {
			set[g.Privilege] = true
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// withGroup is the grant set with the group's rows replaced by want.
func withGroup(p *client.StorageLocationPermissions, group string, want []string) []client.StorageLocationGrant {
	out := []client.StorageLocationGrant{}
	for _, g := range p.Grants {
		if g.Group != group {
			out = append(out, client.StorageLocationGrant{Group: g.Group, Privilege: g.Privilege})
		}
	}
	for _, v := range want {
		out = append(out, client.StorageLocationGrant{Group: group, Privilege: v})
	}
	return out
}

// change moves the group's privileges to want and returns the new ETag.
//
// The PUT is sent with etag (the tag of the state the plan was made from, or
// on create the tag just read). The grant set and its ETag cover every group
// on the location, so another cidp_storage_location_grant on it changes the
// tag. On a 412 the set is read again: if this group's privileges are still
// `have` (or, without strict, on create), the PUT is retried once with the
// fresh tag; otherwise the 412 stands and is reported as drift.
func (r *storageLocationGrantResource) change(ctx context.Context, m *storageLocationGrantModel, have, want []string, etag string, strict bool) ([]string, string, error) {
	loc, group := m.StorageLocation.ValueString(), m.Group.ValueString()
	cur, res, err := r.c.GetStorageLocationPermissions(ctx, loc)
	if err != nil {
		return nil, "", err
	}
	if !strict {
		etag = res.ETag
	}
	// A revoke of rows already gone (revoked in the portal) has nothing to do.
	if len(want) == 0 && len(groupPrivileges(cur, group)) == 0 {
		return nil, res.ETag, nil
	}
	for attempt := 0; ; attempt++ {
		if sameStrings(groupPrivileges(cur, group), want) && etag == res.ETag {
			return want, etag, nil
		}
		p, pres, err := r.c.PutStorageLocationPermissions(ctx, loc, withGroup(cur, group, want), etag)
		if err == nil {
			return groupPrivileges(p, group), pres.ETag, nil
		}
		if attempt > 0 || !client.IsPreconditionFailed(err) {
			return nil, "", err
		}
		var gerr error
		if cur, res, gerr = r.c.GetStorageLocationPermissions(ctx, loc); gerr != nil {
			return nil, "", gerr
		}
		if strict && !sameStrings(groupPrivileges(cur, group), have) {
			return nil, "", err
		}
		etag = res.ETag
	}
}

func lockLocation(name string) func() { return lockSecurable("", "storage_location", name) }

func (r *storageLocationGrantResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan storageLocationGrantModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	want := stringsFromSet(ctx, plan.Privileges, &resp.Diagnostics)
	defer lockLocation(plan.StorageLocation.ValueString())()
	got, etag, err := r.change(ctx, &plan, nil, want, "", false)
	if err != nil {
		addAPIError(&resp.Diagnostics, "grant", plan.what(), err)
		return
	}
	plan.ID = types.StringValue(plan.StorageLocation.ValueString() + "/" + plan.Group.ValueString())
	plan.Privileges = setOfStrings(ctx, got, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *storageLocationGrantResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state storageLocationGrantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cur, res, err := r.c.GetStorageLocationPermissions(ctx, state.StorageLocation.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	have := groupPrivileges(cur, state.Group.ValueString())
	if len(have) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(state.StorageLocation.ValueString() + "/" + state.Group.ValueString())
	state.Privileges = setOfStrings(ctx, have, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *storageLocationGrantResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state storageLocationGrantModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	have := stringsFromSet(ctx, state.Privileges, &resp.Diagnostics)
	want := stringsFromSet(ctx, plan.Privileges, &resp.Diagnostics)
	defer lockLocation(plan.StorageLocation.ValueString())()
	got, etag, err := r.change(ctx, &plan, have, want, getETag(ctx, req.Private), true)
	if err != nil {
		addAPIError(&resp.Diagnostics, "update", plan.what(), err)
		return
	}
	plan.ID = state.ID
	plan.Privileges = setOfStrings(ctx, got, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *storageLocationGrantResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state storageLocationGrantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	have := stringsFromSet(ctx, state.Privileges, &resp.Diagnostics)
	defer lockLocation(state.StorageLocation.ValueString())()
	_, _, err := r.change(ctx, &state, have, nil, getETag(ctx, req.Private), true)
	// The location may already be gone, and its grants with it.
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "revoke", state.what(), err)
	}
}

func (r *storageLocationGrantResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "storage_location/group")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("storage_location"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group"), parts[1])...)
}
