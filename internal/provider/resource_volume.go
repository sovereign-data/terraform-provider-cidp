package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*volumeResource)(nil)
	_ resource.ResourceWithImportState = (*volumeResource)(nil)
)

// NewVolumeResource: cidp_volume over .../schemas/{s}/volumes.
func NewVolumeResource() resource.Resource { return &volumeResource{} }

type volumeResource struct{ c *client.Client }

type volumeModel struct {
	ID           types.String `tfsdk:"id"`
	Workspace    types.String `tfsdk:"workspace"`
	Catalog      types.String `tfsdk:"catalog"`
	Schema       types.String `tfsdk:"schema"`
	Name         types.String `tfsdk:"name"`
	Comment      types.String `tfsdk:"comment"`
	OwnerGroup   types.String `tfsdk:"owner_group"`
	ForceDestroy types.Bool   `tfsdk:"force_destroy"`
	VolumeID     types.String `tfsdk:"volume_id"`
	FullName     types.String `tfsdk:"full_name"`
	VolumeType   types.String `tfsdk:"volume_type"`
	ReadOnly     types.Bool   `tfsdk:"read_only"`
	CreatedAt    types.String `tfsdk:"created_at"`
	CreatedBy    types.String `tfsdk:"created_by"`
}

func (r *volumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *volumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	// comment and owner_group cannot be updated either, but a replace would
	// delete the files (with force_destroy) for a cosmetic edit: fail the
	// plan instead, and leave the replace to an explicit -replace.
	imm := immutable{identity: []string{"workspace", "catalog", "schema", "name"},
		hint: "The volume cannot be updated in the portal either. To recreate it, run `terraform taint <address>`, then apply " +
			"(a volume that holds files also needs `force_destroy = true`, and its files are deleted)."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A managed volume (a folder of files) in a schema. The v1 API has no volume update: a change " +
			"to `workspace`, `catalog`, `schema` or `name` replaces the volume, and a change to `comment` or `owner_group` " +
			"fails the plan, so that a cosmetic edit never deletes files. Destroying (or replacing) a volume that holds files fails unless " +
			"`force_destroy = true`.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, MarkdownDescription: "`workspace/catalog/schema/name`.", PlanModifiers: keep},
			"workspace":   schema.StringAttribute{MarkdownDescription: "Workspace that holds the schema. Changing it replaces the volume.", Required: true, PlanModifiers: replace},
			"catalog":     schema.StringAttribute{MarkdownDescription: "Catalog of the schema. Changing it replaces the volume.", Required: true, PlanModifiers: replace},
			"schema":      schema.StringAttribute{MarkdownDescription: "Schema the volume is created in. Changing it replaces the volume.", Required: true, PlanModifiers: replace},
			"name":        schema.StringAttribute{MarkdownDescription: "Volume name, unique within the schema. Changing it replaces the volume.", Required: true, PlanModifiers: replace},
			"comment":     schema.StringAttribute{MarkdownDescription: "Free-text description. Fixed at create.", Optional: true, PlanModifiers: []planmodifier.String{imm}},
			"owner_group": schema.StringAttribute{MarkdownDescription: "Group that owns the volume. Set by the service when omitted. Fixed at create.", Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), imm}},
			"force_destroy": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Delete the volume with its files on destroy. Default `false`: a volume with files is not destroyed.",
			},
			"volume_id":   schema.StringAttribute{MarkdownDescription: "Service-assigned UUID of the volume.", Computed: true, PlanModifiers: keep},
			"full_name":   schema.StringAttribute{MarkdownDescription: "`catalog.schema.volume`.", Computed: true, PlanModifiers: keep},
			"volume_type": schema.StringAttribute{MarkdownDescription: "Always `MANAGED`: the service stores the files.", Computed: true, PlanModifiers: keep},
			"read_only":   schema.BoolAttribute{MarkdownDescription: "True when the catalog is bound read-only to this workspace.", Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"created_at":  schema.StringAttribute{MarkdownDescription: "When the volume was created (RFC 3339).", Computed: true, PlanModifiers: keep},
			"created_by":  schema.StringAttribute{MarkdownDescription: "Principal that created the volume.", Computed: true, PlanModifiers: keep},
		},
	}
}

func (r *volumeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *volumeModel) fill(in *client.VolumeInfo) {
	m.ID = types.StringValue(fmt.Sprintf("%s/%s/%s/%s", m.Workspace.ValueString(), in.CatalogName, in.SchemaName, in.Name))
	m.Catalog = types.StringValue(in.CatalogName)
	m.Schema = types.StringValue(in.SchemaName)
	m.Name = types.StringValue(in.Name)
	m.Comment = optString(in.Comment)
	m.OwnerGroup = optString(in.OwnerGroup)
	m.VolumeID = types.StringValue(in.VolumeID)
	m.FullName = types.StringValue(in.FullName)
	m.VolumeType = types.StringValue(in.VolumeType)
	m.ReadOnly = types.BoolValue(in.ReadOnly)
	m.CreatedAt = types.StringValue(in.CreatedAt)
	m.CreatedBy = types.StringValue(in.CreatedBy)
}

func (m *volumeModel) what() string {
	return fmt.Sprintf("volume %s.%s.%s", m.Catalog.ValueString(), m.Schema.ValueString(), m.Name.ValueString())
}

func (r *volumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// volumes_create has no Idempotency-Key in the contract: the client sends
	// it once and never retries it.
	v, res, err := r.c.CreateVolume(ctx, plan.Workspace.ValueString(), plan.Catalog.ValueString(), plan.Schema.ValueString(),
		client.VolumeCreate{Name: plan.Name.ValueString(), Comment: strPtr(plan.Comment), OwnerGroup: strPtr(plan.OwnerGroup)})
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", plan.what(), err)
		return
	}
	plan.fill(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *volumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, res, err := r.c.GetVolume(ctx, state.Workspace.ValueString(), state.Catalog.ValueString(), state.Schema.ValueString(), state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	state.fill(v)
	if state.ForceDestroy.IsNull() {
		state.ForceDestroy = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *volumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan volumeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...) // only force_destroy
}

func (r *volumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state volumeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, cat, sch, name := state.Workspace.ValueString(), state.Catalog.ValueString(), state.Schema.ValueString(), state.Name.ValueString()
	// The v1 delete always needs `confirm` and drops the files with it; the
	// guard that keeps data (TF-5) is therefore done here.
	if !state.ForceDestroy.ValueBool() {
		files, err := r.c.ListVolumeFiles(ctx, ws, cat, sch, name)
		if client.IsNotFound(err) {
			return
		}
		if err != nil {
			addAPIError(&resp.Diagnostics, "list the files of", state.what(), err)
			return
		}
		if len(files) > 0 {
			resp.Diagnostics.AddError("Refusing to destroy "+state.what(),
				fmt.Sprintf("The volume holds %d top-level entries. Empty it first, or set force_destroy = true, apply, "+
					"and destroy again to delete it with its files.", len(files)))
			return
		}
	}
	err := r.c.DeleteVolume(ctx, ws, cat, sch, name, getETag(ctx, req.Private))
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "destroy", state.what(), err)
	}
}

func (r *volumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 4, "workspace/catalog/schema/volume")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	for i, a := range []string{"workspace", "catalog", "schema", "name"} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(a), parts[i])...)
	}
}
