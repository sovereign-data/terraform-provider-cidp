package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*workspaceResource)(nil)
	_ resource.ResourceWithImportState = (*workspaceResource)(nil)
)

// NewWorkspaceResource: cidp_workspace over POST/GET/PATCH/DELETE
// /workspaces (catalog service, stable).
func NewWorkspaceResource() resource.Resource { return &workspaceResource{} }

type workspaceResource struct{ c *client.Client }

type workspaceModel struct {
	ID             types.String `tfsdk:"id"`
	Slug           types.String `tfsdk:"slug"`
	DisplayName    types.String `tfsdk:"display_name"`
	ViewerGroups   types.Set    `tfsdk:"viewer_groups"`
	AdminGroup     types.String `tfsdk:"admin_group"`
	ExternalID     types.String `tfsdk:"external_id"`
	DefaultCatalog types.String `tfsdk:"default_catalog"`
	HomeCatalog    types.String `tfsdk:"home_catalog"`
	DefaultSchema  types.String `tfsdk:"default_schema"`
	Status         types.String `tfsdk:"status"`
}

func (r *workspaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (r *workspaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	imm := immutable{identity: []string{"slug"}, hint: immutableHint}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A data workspace. Creating one also creates its home catalog. Only `default_catalog` " +
			"can change in place; the other inputs are fixed at create (the v1 API has no update for them), and a " +
			"change to them fails the plan instead of replacing the workspace.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The slug.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"slug": schema.StringAttribute{
				Required: true, MarkdownDescription: "URL name of the workspace. Changing it replaces the workspace.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"display_name": schema.StringAttribute{
				Required: true, MarkdownDescription: "Name shown in the portal. Fixed at create.",
				PlanModifiers: []planmodifier.String{imm},
			},
			"viewer_groups": schema.SetAttribute{
				Required: true, ElementType: types.StringType,
				MarkdownDescription: "Groups that can see the workspace when it is created: each gets `USE CATALOG`, `USE SCHEMA` and `SELECT` on the home catalog. Fixed at create. Afterwards the service derives the viewers from the grants in the catalog, so the provider keeps the configured value and does not report a difference.",
				PlanModifiers:       []planmodifier.Set{imm},
			},
			"admin_group": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Group that administers the workspace. Fixed at create.",
				PlanModifiers: []planmodifier.String{imm},
			},
			"external_id": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Your own reference for the workspace (filterable in `cidp_workspaces`). Fixed at create.",
				PlanModifiers: []planmodifier.String{imm},
			},
			"default_catalog": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Catalog that unqualified names resolve to. Defaults to the home catalog; can change in place.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"home_catalog": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The catalog created with the workspace.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"default_schema": schema.StringAttribute{
				MarkdownDescription: "Schema that unqualified table names resolve to.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Lifecycle state reported by the service, for example `active`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *workspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *workspaceResource) fill(ctx context.Context, m *workspaceModel, in *client.WorkspaceInfo, d *diagsT) {
	m.ID = types.StringValue(in.Slug)
	m.Slug = types.StringValue(in.Slug)
	m.DisplayName = types.StringValue(in.DisplayName)
	// viewer_groups seeds the workspace's first grants. After that the service
	// derives its viewers from who holds grants in the catalog (design G5), so a
	// cidp_grant revoked or narrowed elsewhere changes it. The configured value
	// is kept; only an import, with nothing in state yet, takes the server's.
	if m.ViewerGroups.IsNull() || m.ViewerGroups.IsUnknown() {
		m.ViewerGroups = setOfStrings(ctx, in.ViewerGroups, d)
	}
	m.AdminGroup = optString(in.AdminGroup)
	m.ExternalID = optString(in.ExternalID)
	m.DefaultCatalog = optString(in.DefaultCatalog)
	m.HomeCatalog = types.StringValue(in.HomeCatalog)
	m.DefaultSchema = types.StringValue(in.DefaultSchema)
	m.Status = types.StringValue(in.Status)
}

func (r *workspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	what := "workspace " + plan.Slug.ValueString()
	ws, res, err := r.c.CreateWorkspace(ctx, client.WorkspaceCreate{
		Slug:         plan.Slug.ValueString(),
		DisplayName:  plan.DisplayName.ValueString(),
		ViewerGroups: stringsFromSet(ctx, plan.ViewerGroups, &resp.Diagnostics),
		AdminGroup:   strPtr(plan.AdminGroup),
		ExternalID:   strPtr(plan.ExternalID),
	})
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", what, err)
		return
	}
	etag := res.ETag
	if want := strPtr(plan.DefaultCatalog); want != nil && (ws.DefaultCatalog == nil || *ws.DefaultCatalog != *want) {
		// Track the object as soon as it exists, so a failure below does not
		// orphan it.
		r.fill(ctx, &plan, ws, &resp.Diagnostics)
		plan.DefaultCatalog = types.StringPointerValue(want)
		if etag == "" {
			if _, gr, gerr := r.c.GetWorkspace(ctx, ws.Slug); gerr == nil {
				etag = gr.ETag
			}
		}
		ws, res, err = r.c.UpdateWorkspace(ctx, ws.Slug, client.WorkspaceUpdate{DefaultCatalog: want}, etag)
		if err != nil {
			resp.State.Set(ctx, &plan)
			addAPIError(&resp.Diagnostics, "set default_catalog of", what, err)
			return
		}
		etag = res.ETag
	}
	r.fill(ctx, &plan, ws, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *workspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, res, err := r.c.GetWorkspace(ctx, state.Slug.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", "workspace "+state.Slug.ValueString(), err)
		return
	}
	r.fill(ctx, &state, ws, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *workspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	etag := getETag(ctx, req.Private)
	if !plan.DefaultCatalog.IsUnknown() && !plan.DefaultCatalog.Equal(state.DefaultCatalog) {
		var ws *client.WorkspaceInfo
		var res *client.Response
		err := r.retryOnOwnTag(ctx, &state, &etag, func(tag string) error {
			var uerr error
			ws, res, uerr = r.c.UpdateWorkspace(ctx, state.Slug.ValueString(),
				client.WorkspaceUpdate{DefaultCatalog: strPtr(plan.DefaultCatalog)}, tag)
			return uerr
		})
		if err != nil {
			addAPIError(&resp.Diagnostics, "update", "workspace "+state.Slug.ValueString(), err)
			return
		}
		etag = res.ETag
		r.fill(ctx, &plan, ws, &resp.Diagnostics)
	} else {
		plan = state
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *workspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	etag := getETag(ctx, req.Private)
	err := r.retryOnOwnTag(ctx, &state, &etag, func(tag string) error {
		return r.c.DeleteWorkspace(ctx, state.Slug.ValueString(), tag)
	})
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "delete", "workspace "+state.Slug.ValueString(), err)
	}
}

// retryOnOwnTag runs op with If-Match. The workspace's ETag also changes
// when its schemas, grants and catalog bindings change, which other
// resources do in the same apply or destroy (seen live: destroy deleted the
// schemas and the binding, then the workspace's DELETE got 412). On a 412
// the workspace is read again: if the fields this resource manages still
// match state, op is retried once with the fresh tag; if they changed, the
// 412 stands and is reported as drift.
func (r *workspaceResource) retryOnOwnTag(ctx context.Context, state *workspaceModel, etag *string, op func(string) error) error {
	err := op(*etag)
	if !client.IsPreconditionFailed(err) {
		return err
	}
	cur, res, gerr := r.c.GetWorkspace(ctx, state.Slug.ValueString())
	if gerr != nil {
		return gerr
	}
	var d diagsT
	fresh := *state
	r.fill(ctx, &fresh, cur, &d)
	if d.HasError() || !fresh.DisplayName.Equal(state.DisplayName) || !fresh.ViewerGroups.Equal(state.ViewerGroups) ||
		!fresh.AdminGroup.Equal(state.AdminGroup) || !fresh.ExternalID.Equal(state.ExternalID) ||
		!fresh.DefaultCatalog.Equal(state.DefaultCatalog) {
		return err
	}
	*etag = res.ETag
	return op(*etag)
}

// ImportState is supported for adopting existing workspaces, but is not
// documented (see CLAUDE.md: examples create, they do not import).
func (r *workspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("slug"), req, resp)
}
