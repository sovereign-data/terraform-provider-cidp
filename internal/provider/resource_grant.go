package provider

import (
	"context"
	"sort"
	"sync"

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
	_ resource.ResourceWithConfigure   = (*grantResource)(nil)
	_ resource.ResourceWithImportState = (*grantResource)(nil)
)

// NewGrantResource: cidp_grant over GET/PATCH
// /workspaces/{ws}/permissions/{securable_type}/{full_name}.
//
// allPrivileges is the service's PRIVILEGES list (portal_data/governance.py).
var allPrivileges = []string{"USE CATALOG", "USE SCHEMA", "BROWSE", "READ METADATA", "SELECT", "MODIFY",
	"CREATE SCHEMA", "CREATE TABLE", "APPLY TAG", "MANAGE", "ALL PRIVILEGES", "READ PERSONAL"}

// One resource owns the direct privileges of one principal on one
// securable: it is authoritative for that pair and leaves every other
// principal, inherited privileges and the owner alone.
func NewGrantResource() resource.Resource { return &grantResource{} }

// securableLocks serialises this process's writes to one permissions
// document. Every cidp_grant on a securable shares its ETag. Without
// the lock, N grants applied in parallel would race, and each would use up
// its one 412 retry on the others. The one retry stays for changes made
// outside Terraform.
var securableLocks sync.Map // "ws/type/full_name" → *sync.Mutex

func lockSecurable(ws, st, fn string) func() {
	v, _ := securableLocks.LoadOrStore(ws+"/"+st+"/"+fn, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

type grantResource struct{ c *client.Client }

type grantModel struct {
	ID            types.String `tfsdk:"id"`
	Workspace     types.String `tfsdk:"workspace"`
	SecurableType types.String `tfsdk:"securable_type"`
	FullName      types.String `tfsdk:"full_name"`
	Principal     types.String `tfsdk:"principal"`
	Privileges    types.Set    `tfsdk:"privileges"`
}

func (r *grantResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_grant"
}

func (r *grantResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The direct privileges of one principal (group) on one catalog, schema or table. " +
			"Authoritative for that principal on that securable: privileges granted to it outside Terraform are removed " +
			"on the next apply. Other principals, inherited privileges and the owner are not touched.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`workspace/securable_type/full_name/principal`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace": schema.StringAttribute{MarkdownDescription: "Workspace the securable is reached through. Changing it replaces the grant.", Required: true, PlanModifiers: replace},
			"securable_type": schema.StringAttribute{
				Required: true, MarkdownDescription: "`catalog`, `schema` or `table`.",
				Validators:    []validator.String{stringvalidator.OneOf("catalog", "schema", "table")},
				PlanModifiers: replace,
			},
			"full_name": schema.StringAttribute{
				Required: true, MarkdownDescription: "`catalog`, `catalog.schema` or `catalog.schema.table`.",
				PlanModifiers: replace,
			},
			"principal": schema.StringAttribute{Required: true, MarkdownDescription: "Group name.", PlanModifiers: replace},
			"privileges": schema.SetAttribute{
				Required: true, ElementType: types.StringType,
				MarkdownDescription: "Privileges, spelled as the service spells them, with spaces: `USE CATALOG`, `USE SCHEMA`, " +
					"`BROWSE`, `READ METADATA`, `SELECT`, `MODIFY`, `CREATE SCHEMA`, `CREATE TABLE`, `APPLY TAG`, `MANAGE`, " +
					"`ALL PRIVILEGES`, `READ PERSONAL`. Not every privilege is valid on every securable type (a schema has no " +
					"`USE CATALOG`; a table has no `USE SCHEMA`); the service rejects those at apply time.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf(allPrivileges...)),
				},
			},
		},
	}
}

func (r *grantResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *grantModel) what() string {
	return "privileges of " + m.Principal.ValueString() + " on " + m.SecurableType.ValueString() + " " + m.FullName.ValueString()
}

func (m *grantModel) key() (string, string, string) {
	return m.Workspace.ValueString(), m.SecurableType.ValueString(), m.FullName.ValueString()
}

// direct returns the principal's own (not inherited) privileges.
func direct(p *client.PermissionsInfo, principal string) []string {
	set := map[string]bool{}
	for _, a := range p.PrivilegeAssignments {
		if a.Principal == principal && (a.InheritedFrom == nil || *a.InheritedFrom == "") {
			for _, v := range a.Privileges {
				set[v] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func diff(have, want []string) (add, remove []string) {
	h, w := map[string]bool{}, map[string]bool{}
	for _, v := range have {
		h[v] = true
	}
	for _, v := range want {
		w[v] = true
		if !h[v] {
			add = append(add, v)
		}
	}
	for _, v := range have {
		if !w[v] {
			remove = append(remove, v)
		}
	}
	sort.Strings(add)
	sort.Strings(remove)
	return add, remove
}

// apply moves the principal's direct privileges from `have` to `want`, with
// If-Match on the tag `have` was read under.
//
// The permissions document (and its ETag) covers every principal on the
// securable, so another cidp_grant on the same securable, often in the
// same apply, changes the tag. On a 412 the document is read again. If this
// principal's direct privileges are still `have`, the change is retried once
// with the fresh tag. If they changed and strict is set (update, delete:
// `have` is the state the plan was made from), the 412 stands and is
// reported as drift. Without strict (create), the diff is redone against
// what was just read.
func (r *grantResource) apply(ctx context.Context, m *grantModel, have, want []string, etag string, strict bool, d *diagsT) (string, bool) {
	etag, err := r.change(ctx, m, have, want, etag, strict, d)
	if err != nil {
		addAPIError(d, "update", m.what(), err)
		return "", false
	}
	return etag, true
}

func (r *grantResource) change(ctx context.Context, m *grantModel, have, want []string, etag string, strict bool, d *diagsT) (string, error) {
	ws, st, fn := m.key()
	principal := m.Principal.ValueString()
	for attempt := 0; ; attempt++ {
		add, remove := diff(have, want)
		if len(add) == 0 && len(remove) == 0 {
			m.Privileges = setOfStrings(ctx, want, d)
			return etag, nil
		}
		p, res, err := r.c.UpdatePermissions(ctx, ws, st, fn,
			[]client.PermissionsChange{{Principal: principal, Add: add, Remove: remove}}, etag)
		if err == nil {
			m.Privileges = setOfStrings(ctx, direct(p, principal), d)
			return res.ETag, nil
		}
		if attempt > 0 || !client.IsPreconditionFailed(err) {
			return "", err
		}
		cur, gres, gerr := r.c.GetPermissions(ctx, ws, st, fn)
		if gerr != nil {
			return "", gerr
		}
		fresh := direct(cur, principal)
		if strict && !sameStrings(fresh, have) {
			return "", err
		}
		have, etag = fresh, gres.ETag
	}
}

func sameStrings(a, b []string) bool {
	add, remove := diff(a, b)
	return len(add) == 0 && len(remove) == 0
}

func (r *grantResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan grantModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, st, fn := plan.key()
	defer lockSecurable(ws, st, fn)()
	cur, res, err := r.c.GetPermissions(ctx, ws, st, fn)
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", plan.what(), err)
		return
	}
	want := stringsFromSet(ctx, plan.Privileges, &resp.Diagnostics)
	etag, ok := r.apply(ctx, &plan, direct(cur, plan.Principal.ValueString()), want, res.ETag, false, &resp.Diagnostics)
	if !ok {
		return
	}
	plan.ID = types.StringValue(ws + "/" + st + "/" + fn + "/" + plan.Principal.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *grantResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state grantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, st, fn := state.key()
	cur, res, err := r.c.GetPermissions(ctx, ws, st, fn)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	have := direct(cur, state.Principal.ValueString())
	if len(have) == 0 {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(ws + "/" + st + "/" + fn + "/" + state.Principal.ValueString())
	state.Privileges = setOfStrings(ctx, have, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *grantResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state grantModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The diff is against the state Terraform planned from, sent with that
	// state's ETag: if someone changed the grants since, the service answers
	// 412 and the plan is reported stale rather than applied over them.
	have := stringsFromSet(ctx, state.Privileges, &resp.Diagnostics)
	want := stringsFromSet(ctx, plan.Privileges, &resp.Diagnostics)
	defer lockSecurable(plan.key())()
	etag, ok := r.apply(ctx, &plan, have, want, getETag(ctx, req.Private), true, &resp.Diagnostics)
	if !ok {
		return
	}
	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *grantResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state grantModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	have := stringsFromSet(ctx, state.Privileges, &resp.Diagnostics)
	defer lockSecurable(state.key())()
	_, err := r.change(ctx, &state, have, nil, getETag(ctx, req.Private), true, &resp.Diagnostics)
	// The securable may already be gone (destroyed in the same run).
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "revoke", state.what(), err)
	}
}

func (r *grantResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// full_name has dots, never slashes; the principal is last and may not
	// contain a slash either.
	parts, err := splitID(req.ID, 4, "workspace/securable_type/full_name/principal")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	for i, a := range []string{"workspace", "securable_type", "full_name", "principal"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
}
