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
	_ resource.ResourceWithConfigure   = (*jobResource)(nil)
	_ resource.ResourceWithImportState = (*jobResource)(nil)
)

// NewJobResource: cidp_job over GET/PATCH
// /workspaces/{ws}/projects/{p}/jobs/{name}.
//
// Jobs are defined in the project's git repository and deployed by the
// service; the v1 API has no job create or delete. This resource adopts a
// deployed job and manages the one thing the API lets a caller change:
// whether it is enabled.
func NewJobResource() resource.Resource { return &jobResource{} }

type jobResource struct{ c *client.Client }

type jobModel struct {
	ID             types.String `tfsdk:"id"`
	Workspace      types.String `tfsdk:"workspace"`
	Project        types.String `tfsdk:"project"`
	Name           types.String `tfsdk:"name"`
	Enabled        types.Bool   `tfsdk:"enabled"`
	DisabledReason types.String `tfsdk:"disabled_reason"`
	Deployed       types.Bool   `tfsdk:"deployed"`
	Schedule       types.String `tfsdk:"schedule"`
	RunAs          types.String `tfsdk:"run_as"`
	CommitSHA      types.String `tfsdk:"commit_sha"`
}

func (r *jobResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_job"
}

func (r *jobResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Whether a deployed job runs. Jobs are defined in the project's repository and deployed by " +
			"the service, not created through the API: this resource takes over an existing job and sets `enabled`. " +
			"Destroy only stops Terraform tracking the job; the job and its enabled state stay as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`workspace/project/name`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace": schema.StringAttribute{MarkdownDescription: "Workspace slug. Changing it points the resource at another job.", Required: true, PlanModifiers: replace},
			"project":   schema.StringAttribute{Required: true, MarkdownDescription: "Project slug.", PlanModifiers: replace},
			"name":      schema.StringAttribute{Required: true, MarkdownDescription: "Job name as deployed.", PlanModifiers: replace},
			"enabled":   schema.BoolAttribute{MarkdownDescription: "Whether the job runs on its schedule and triggers.", Required: true},
			// The rest is read back on every refresh and may change outside
			// Terraform (a redeploy, a disable by the service), so no
			// UseStateForUnknown.
			"disabled_reason": schema.StringAttribute{MarkdownDescription: "Why the service holds the job disabled, if it does (for example, the project has no job principal yet).", Computed: true},
			"deployed":        schema.BoolAttribute{MarkdownDescription: "Whether the job is deployed.", Computed: true},
			"schedule":        schema.StringAttribute{MarkdownDescription: "Cron schedule, or null.", Computed: true},
			"run_as":          schema.StringAttribute{MarkdownDescription: "Principal the job runs as.", Computed: true},
			"commit_sha":      schema.StringAttribute{MarkdownDescription: "Git commit the job was deployed from.", Computed: true},
		},
	}
}

func (r *jobResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *jobModel) fill(in *client.JobInfo) {
	m.ID = types.StringValue(m.Workspace.ValueString() + "/" + m.Project.ValueString() + "/" + in.Name)
	m.Name = types.StringValue(in.Name)
	m.Enabled = types.BoolValue(in.Enabled)
	m.DisabledReason = optString(in.DisabledReason)
	m.Deployed = types.BoolValue(in.Deployed)
	m.Schedule = optString(in.Schedule)
	m.RunAs = types.StringValue(in.RunAs)
	m.CommitSHA = optString(in.CommitSHA)
}

func (m *jobModel) what() string {
	return "job " + m.Name.ValueString() + " in project " + m.Workspace.ValueString() + "/" + m.Project.ValueString()
}

// setEnabled reads the job and PATCHes `enabled` if it differs.
func (r *jobResource) setEnabled(ctx context.Context, m *jobModel, etag string, d *diagsT) (string, bool) {
	ws, p, n := m.Workspace.ValueString(), m.Project.ValueString(), m.Name.ValueString()
	want := m.Enabled.ValueBool()
	if etag == "" {
		j, res, err := r.c.GetJob(ctx, ws, p, n)
		if client.IsNotFound(err) {
			d.AddError("Job not deployed: "+m.what(),
				"The job does not exist. Jobs are created by deploying the project (its job definitions in git); "+
					"deploy it first, then apply again.")
			return "", false
		}
		if err != nil {
			addAPIError(d, "read", m.what(), err)
			return "", false
		}
		if j.Enabled == want {
			m.fill(j)
			return res.ETag, true
		}
		etag = res.ETag
	}
	j, res, err := r.c.UpdateJob(ctx, ws, p, n, want, etag)
	if err != nil {
		addAPIError(d, "update", m.what(), err)
		return "", false
	}
	m.fill(j)
	return res.ETag, true
}

func (r *jobResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan jobModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	etag, ok := r.setEnabled(ctx, &plan, "", &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *jobResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state jobModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	j, res, err := r.c.GetJob(ctx, state.Workspace.ValueString(), state.Project.ValueString(), state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	state.fill(j)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *jobResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan jobModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// PATCH with the ETag from the last refresh: a change made since is a 412.
	// Without a stored tag, setEnabled reads the job first.
	etag, ok := r.setEnabled(ctx, &plan, getETag(ctx, req.Private), &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, etag)...)
}

func (r *jobResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("Job left in place",
		"The v1 API has no job delete: the job was removed from Terraform state only. "+
			"Remove it from the project's job definitions and redeploy to delete it.")
}

func (r *jobResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 3, "workspace/project/name")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	for i, a := range []string{"workspace", "project", "name"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
}
