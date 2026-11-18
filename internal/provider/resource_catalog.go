package provider

import (
	"context"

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
	_ resource.ResourceWithConfigure   = (*catalogResource)(nil)
	_ resource.ResourceWithImportState = (*catalogResource)(nil)
)

// NewCatalogResource: cidp_catalog over /catalogs (data.admin).
// Bindings to workspaces are managed with cidp_catalog_binding.
func NewCatalogResource() resource.Resource { return &catalogResource{} }

type catalogResource struct{ c *client.Client }

type catalogModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	OwnerGroup      types.String `tfsdk:"owner_group"`
	Comment         types.String `tfsdk:"comment"`
	Isolation       types.String `tfsdk:"isolation"`
	StorageLocation types.String `tfsdk:"storage_location"`
	HomeWorkspace   types.String `tfsdk:"home_workspace"`
	Location        types.String `tfsdk:"location"`
}

func (r *catalogResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalog"
}

func (r *catalogResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	imm := immutable{identity: []string{"name"}, hint: immutableHint}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A shared catalog (needs `data.admin`). Bind it to workspaces with `cidp_catalog_binding`. " +
			"`comment` and `isolation` change in place; `owner_group` and `storage_location` are fixed at create. " +
			"The service only deletes a catalog that holds nothing but an empty `default` schema, and never a workspace's home catalog.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: "The catalog name.", PlanModifiers: keep},
			"name": schema.StringAttribute{
				MarkdownDescription: "Catalog name: 2 to 40 lowercase letters, digits or `_`, starting with a letter. Changing it replaces the catalog.",
				Required:            true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"owner_group": schema.StringAttribute{
				Required: true, MarkdownDescription: "Group that owns the catalog. Fixed at create.",
				PlanModifiers: []planmodifier.String{imm},
			},
			"comment": schema.StringAttribute{MarkdownDescription: "Free-text description. Changes in place.", Optional: true},
			"isolation": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "`open` (any workspace may bind it) or `isolated` (only its bindings). Server default `open`.",
				Validators:          []validator.String{stringvalidator.OneOf("open", "isolated")},
				PlanModifiers:       keep,
			},
			"storage_location": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Name of a storage location for the catalog's data. Fixed at create.",
				PlanModifiers: []planmodifier.String{imm},
			},
			"home_workspace": schema.StringAttribute{MarkdownDescription: "Workspace whose home catalog this is; null for a shared catalog.", Computed: true, PlanModifiers: keep},
			"location":       schema.StringAttribute{MarkdownDescription: "Storage path of the catalog's data.", Computed: true, PlanModifiers: keep},
		},
	}
}

func (r *catalogResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *catalogModel) fill(in *client.CatalogInfo) {
	m.ID = types.StringValue(in.Name)
	m.Name = types.StringValue(in.Name)
	m.OwnerGroup = optString(in.OwnerGroup)
	m.Comment = optString(in.Comment)
	m.Isolation = types.StringValue(in.Isolation)
	m.StorageLocation = optString(in.StorageLocation)
	m.HomeWorkspace = optString(in.HomeWorkspace)
	m.Location = optString(in.Location)
}

func (r *catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan catalogModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.CatalogCreate{
		Name:            plan.Name.ValueString(),
		OwnerGroup:      plan.OwnerGroup.ValueString(),
		Comment:         strPtr(plan.Comment),
		StorageLocation: strPtr(plan.StorageLocation),
	}
	if s := strPtr(plan.Isolation); s != nil {
		in.Isolation = *s
	}
	cat, res, err := r.c.CreateCatalog(ctx, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", "catalog "+in.Name, err)
		return
	}
	plan.fill(cat)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state catalogModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	cat, res, err := r.c.GetCatalog(ctx, state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", "catalog "+state.Name.ValueString(), err)
		return
	}
	state.fill(cat)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state catalogModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var upd client.CatalogUpdate
	if !plan.Isolation.IsUnknown() && !plan.Isolation.Equal(state.Isolation) {
		upd.Isolation = strPtr(plan.Isolation)
	}
	if !plan.Comment.Equal(state.Comment) {
		c := plan.Comment.ValueString() // null clears: sent as ""
		upd.Comment = &c
	}
	etag := getETag(ctx, req.Private)
	if upd.Isolation != nil || upd.Comment != nil {
		var cat *client.CatalogInfo
		var res *client.Response
		err := r.retryOnOwnTag(ctx, &state, &etag, func(tag string) error {
			var e error
			cat, res, e = r.c.UpdateCatalog(ctx, state.Name.ValueString(), upd, tag)
			return e
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "update", "catalog "+state.Name.ValueString(), err)
			return
		}
		etag = res.ETag
		plan.fill(cat)
	} else {
		plan = state
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state catalogModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	etag := getETag(ctx, req.Private)
	err := r.retryOnOwnTag(ctx, &state, &etag, func(tag string) error {
		return r.c.DeleteCatalog(ctx, state.Name.ValueString(), tag)
	})
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "destroy", "catalog "+state.Name.ValueString(), err)
	}
}

// retryOnOwnTag runs op with If-Match. The catalog's ETag also covers its
// bindings, which cidp_catalog_binding changes, often in the same
// apply. On a 412 the catalog is read again: if the fields this resource
// manages still match state, op is retried once with the fresh tag; if they
// changed, the 412 stands and is reported as drift.
func (r *catalogResource) retryOnOwnTag(ctx context.Context, state *catalogModel, etag *string, op func(string) error) error {
	err := op(*etag)
	if !client.IsPreconditionFailed(err) {
		return err
	}
	cur, res, gerr := r.c.GetCatalog(ctx, state.Name.ValueString())
	if gerr != nil {
		return gerr
	}
	var fresh catalogModel
	fresh.fill(cur)
	if !fresh.OwnerGroup.Equal(state.OwnerGroup) || !fresh.Comment.Equal(state.Comment) ||
		!fresh.Isolation.Equal(state.Isolation) || !fresh.StorageLocation.Equal(state.StorageLocation) {
		return err
	}
	*etag = res.ETag
	return op(*etag)
}

func (r *catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}
