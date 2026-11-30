package provider

import (
	"context"
	"errors"
	"fmt"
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
	_ resource.ResourceWithConfigure   = (*projectPrincipalResource)(nil)
	_ resource.ResourceWithImportState = (*projectPrincipalResource)(nil)
)

// NewProjectPrincipalResource: cidp_project_principal over
// .../projects/{p}/principal (data.admin).
//
// The service creates a Keycloak client for the project's jobs and keeps its
// secret in its own store; no answer carries the secret, so none reaches
// state. The PUT only creates (a second one is 409) and has no Idempotency-Key,
// so it is sent once. There is no update: the groups are fixed at create.
func NewProjectPrincipalResource() resource.Resource { return &projectPrincipalResource{} }

type projectPrincipalResource struct{ c *client.Client }

type projectPrincipalModel struct {
	ID        types.String `tfsdk:"id"`
	Workspace types.String `tfsdk:"workspace"`
	Project   types.String `tfsdk:"project"`
	Groups    types.Set    `tfsdk:"groups"`
	ClientID  types.String `tfsdk:"client_id"`
	Username  types.String `tfsdk:"username"`
	CreatedAt types.String `tfsdk:"created_at"`
	CreatedBy types.String `tfsdk:"created_by"`
}

func (r *projectPrincipalResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_principal"
}

func (r *projectPrincipalResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	// A replace deletes the principal before the new one is made, and the
	// create can still be refused (a group not allowed, no CAN RUN, Keycloak):
	// the project's jobs would stay held. A change fails the plan instead.
	imm := immutable{identity: []string{"workspace", "project"},
		hint: "The API cannot change a service principal's groups. To change them, run `terraform taint <address>`, then " +
			"apply: the principal is deleted and created again, and the project's service-principal jobs are held in between."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The service principal of a project (needs `data.admin`): a Keycloak client the project's jobs with " +
			"`run_as: service_principal` run as. The service creates the client and keeps its secret; the secret is never " +
			"returned, so it is not in state. Until a project has one, such jobs are held with `disabled_reason = " +
			"\"needs_principal\"`; creating it enables them, and destroying it holds them again. `groups` is fixed at create.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: "`workspace/project`.", PlanModifiers: keep},
			"workspace": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Workspace of the project. Changing it replaces the principal."},
			"project": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Project slug. Changing it replaces the principal."},
			"groups": schema.SetAttribute{
				Required: true, ElementType: types.StringType,
				MarkdownDescription: "Groups the principal is put in, 1 to 20: each must be a viewer or admin group of the " +
					"workspace, or the owner group or a grantee of the project. One of them needs `CAN RUN` on the project, or " +
					"the service refuses the principal. Fixed at create.",
				Validators: []validator.Set{
					setvalidator.SizeBetween(1, 20),
					setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 255)),
				},
				PlanModifiers: []planmodifier.Set{imm},
			},
			"client_id": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "Keycloak client ID (`portal-data-sp-<workspace>-<project>`)."},
			"username": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "The client's service-account user, as runs and audit records show it."},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "When the principal was created (RFC 3339)."},
			"created_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Who created the principal."},
		},
	}
}

func (r *projectPrincipalResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *projectPrincipalModel) what() string {
	return "service principal of project " + m.Workspace.ValueString() + "/" + m.Project.ValueString()
}

func (m *projectPrincipalModel) fill(ctx context.Context, in *client.PrincipalInfo, d *diagsT) {
	m.ID = types.StringValue(m.Workspace.ValueString() + "/" + m.Project.ValueString())
	m.Groups = setOfStrings(ctx, in.Groups, d)
	m.ClientID = optString(in.ClientID)
	m.Username = optString(in.Username)
	m.CreatedAt = optString(in.CreatedAt)
	m.CreatedBy = optString(in.CreatedBy)
}

func (r *projectPrincipalResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectPrincipalModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, p := plan.Workspace.ValueString(), plan.Project.ValueString()
	groups := stringsFromSet(ctx, plan.Groups, &resp.Diagnostics)
	sort.Strings(groups)
	pr, res, err := r.c.CreatePrincipal(ctx, ws, p, groups)
	if errors.Is(err, client.ErrConflict) {
		// The 409 also answers "no group can run the project's jobs"; only a
		// principal that is already there gets this explanation.
		if cur, _, gerr := r.c.GetPrincipal(ctx, ws, p); gerr == nil && cur.Exists {
			resp.Diagnostics.AddError("Project already has a service principal: "+plan.what(),
				fmt.Sprintf("A project has at most one service principal, and this one was created by %s at %s. "+
					"The create is sent once and not retried, so if an earlier apply lost the service's answer, this "+
					"is the principal it made. Delete it in the portal, then apply again.\n\n%v",
					optString(cur.CreatedBy).ValueString(), optString(cur.CreatedAt).ValueString(), err))
			return
		}
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", plan.what(), err)
		return
	}
	etag := res.ETag
	if etag == "" {
		// An unconditional write may answer without a tag: read it.
		if pr, res, err = r.c.GetPrincipal(ctx, ws, p); err != nil {
			addAPIError(&resp.Diagnostics, "read", plan.what(), err)
			return
		}
		etag = res.ETag
	}
	plan.fill(ctx, pr, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *projectPrincipalResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectPrincipalModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pr, res, err := r.c.GetPrincipal(ctx, state.Workspace.ValueString(), state.Project.ValueString())
	if client.IsNotFound(err) || (err == nil && !pr.Exists) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	state.fill(ctx, pr, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

// Update: every attribute either replaces the principal or is fixed at
// create (the plan fails), so there is nothing to send.
func (r *projectPrincipalResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectPrincipalModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete sends the tag of the last read. That tag also covers fields the
// resource does not own (last_used_at moves with every run): on a 412 the
// principal is read again, and if its groups are still those in state the
// delete is retried once with the fresh tag; otherwise the 412 stands.
func (r *projectPrincipalResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectPrincipalModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, p := state.Workspace.ValueString(), state.Project.ValueString()
	have := stringsFromSet(ctx, state.Groups, &resp.Diagnostics)
	_, err := r.c.DeletePrincipal(ctx, ws, p, getETag(ctx, req.Private))
	if client.IsPreconditionFailed(err) {
		pr, res, gerr := r.c.GetPrincipal(ctx, ws, p)
		switch {
		case client.IsNotFound(gerr) || (gerr == nil && !pr.Exists):
			return // deleted meanwhile
		case gerr != nil:
			err = gerr
		case sameStrings(pr.Groups, have) && optString(pr.ClientID).Equal(state.ClientID):
			_, err = r.c.DeletePrincipal(ctx, ws, p, res.ETag)
		}
	}
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "destroy", state.what(), err)
	}
}

func (r *projectPrincipalResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "workspace/project")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), parts[1])...)
}
