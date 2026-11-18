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
	_ resource.ResourceWithConfigure   = (*projectResource)(nil)
	_ resource.ResourceWithImportState = (*projectResource)(nil)
)

// NewProjectResource: cidp_project over /workspaces/{ws}/projects.
func NewProjectResource() resource.Resource { return &projectResource{} }

type projectResource struct{ c *client.Client }

type projectModel struct {
	ID          types.String `tfsdk:"id"`
	Workspace   types.String `tfsdk:"workspace"`
	Slug        types.String `tfsdk:"slug"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	OwnerGroup  types.String `tfsdk:"owner_group"`
	GitURL      types.String `tfsdk:"git_url"`
	Branch      types.String `tfsdk:"branch"`
	Template    types.String `tfsdk:"template"`
	ProjectID   types.String `tfsdk:"project_id"`
	Type        types.String `tfsdk:"type"`
	CreatedAt   types.String `tfsdk:"created_at"`
	CreatedBy   types.String `tfsdk:"created_by"`
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	imm := immutable{identity: []string{"workspace", "slug"}, hint: immutableHint}
	fixed := []planmodifier.String{stringplanmodifier.UseStateForUnknown(), imm}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project (a git-backed folder of code and job definitions) in a workspace. The v1 API " +
			"has no project update: the inputs other than `workspace` and `slug` are fixed at create, and changing " +
			"them fails the plan instead of replacing the project (which would delete its files and jobs). " +
			"Destroy deletes the project.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, MarkdownDescription: "`workspace/slug`.", PlanModifiers: keep},
			"workspace":   schema.StringAttribute{MarkdownDescription: "Workspace the project belongs to. Changing it replaces the project.", Required: true, PlanModifiers: replace},
			"slug":        schema.StringAttribute{MarkdownDescription: "URL name of the project, unique in the workspace. Changing it replaces the project.", Required: true, PlanModifiers: replace},
			"name":        schema.StringAttribute{MarkdownDescription: "Display name. Set by the service when omitted. Fixed at create.", Optional: true, Computed: true, PlanModifiers: fixed},
			"description": schema.StringAttribute{MarkdownDescription: "Free-text description. Fixed at create.", Optional: true, Computed: true, PlanModifiers: fixed},
			"owner_group": schema.StringAttribute{
				Optional: true, Computed: true, PlanModifiers: fixed,
				MarkdownDescription: "Group that owns the project; one of the workspace's groups the principal is in.",
			},
			"git_url": schema.StringAttribute{
				Optional: true, PlanModifiers: []planmodifier.String{imm},
				MarkdownDescription: "Remote git repository to clone. Fixed at create.",
			},
			"branch": schema.StringAttribute{
				Optional: true, Computed: true, PlanModifiers: fixed,
				MarkdownDescription: "Default branch. Server default `main`. Fixed at create.",
			},
			"template": schema.StringAttribute{
				Optional: true, PlanModifiers: []planmodifier.String{imm},
				MarkdownDescription: "Template to scaffold the project from. Fixed at create.",
			},
			"project_id": schema.StringAttribute{MarkdownDescription: "Service-assigned UUID of the project.", Computed: true, PlanModifiers: keep},
			"type":       schema.StringAttribute{MarkdownDescription: "How the project was created, `blank` unless from a template.", Computed: true, PlanModifiers: keep},
			"created_at": schema.StringAttribute{MarkdownDescription: "When the project was created (RFC 3339).", Computed: true, PlanModifiers: keep},
			"created_by": schema.StringAttribute{MarkdownDescription: "Principal that created the project.", Computed: true, PlanModifiers: keep},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *projectModel) fill(in *client.ProjectInfo) {
	m.ID = types.StringValue(m.Workspace.ValueString() + "/" + in.Slug)
	m.Slug = types.StringValue(in.Slug)
	m.Name = types.StringValue(in.Name)
	m.Description = types.StringValue(in.Description)
	m.OwnerGroup = optString(in.OwnerGroup)
	m.GitURL = optString(in.GitURL)
	m.Branch = types.StringValue(in.DefaultBranch)
	// template is echoed by the service only when set; keep what was asked.
	if in.Template != nil && *in.Template != "" {
		m.Template = types.StringValue(*in.Template)
	}
	m.ProjectID = types.StringValue(in.ID)
	m.Type = types.StringValue(in.Type)
	m.CreatedAt = types.StringValue(in.CreatedAt)
	m.CreatedBy = optString(in.CreatedBy)
}

func (m *projectModel) what() string {
	return "project " + m.Workspace.ValueString() + "/" + m.Slug.ValueString()
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.ProjectCreate{
		Slug:       plan.Slug.ValueString(),
		OwnerGroup: strPtr(plan.OwnerGroup),
		GitURL:     strPtr(plan.GitURL),
		Template:   strPtr(plan.Template),
	}
	if s := strPtr(plan.Name); s != nil {
		in.Name = *s
	}
	if s := strPtr(plan.Description); s != nil {
		in.Description = *s
	}
	if s := strPtr(plan.Branch); s != nil {
		in.Branch = *s
	}
	p, res, err := r.c.CreateProject(ctx, plan.Workspace.ValueString(), in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", plan.what(), err)
		return
	}
	plan.fill(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, res, err := r.c.GetProject(ctx, state.Workspace.ValueString(), state.Slug.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	state.fill(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

// Update is never reached with a real change: every input either replaces
// or is refused at plan time. It only carries state forward.
func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.DeleteProject(ctx, state.Workspace.ValueString(), state.Slug.ValueString(), getETag(ctx, req.Private))
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "destroy", state.what(), err)
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "workspace/slug")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("slug"), parts[1])...)
}
