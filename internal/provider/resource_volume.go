package provider

import (
	"context"
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

var (
	_ resource.ResourceWithConfigure      = (*volumeResource)(nil)
	_ resource.ResourceWithImportState    = (*volumeResource)(nil)
	_ resource.ResourceWithValidateConfig = (*volumeResource)(nil)
	_ resource.ResourceWithUpgradeState   = (*volumeResource)(nil)
)

// storagePathRE: folders below the storage location, without a leading or
// trailing '/' (the service strips them, and would then answer a path that
// differs from the configuration).
var storagePathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

// NewVolumeResource: cidp_volume over .../schemas/{s}/volumes.
func NewVolumeResource() resource.Resource { return &volumeResource{} }

type volumeResource struct{ c *client.Client }

type volumeModel struct {
	ID              types.String `tfsdk:"id"`
	Workspace       types.String `tfsdk:"workspace"`
	Catalog         types.String `tfsdk:"catalog"`
	Schema          types.String `tfsdk:"schema"`
	Name            types.String `tfsdk:"name"`
	Comment         types.String `tfsdk:"comment"`
	OwnerGroup      types.String `tfsdk:"owner_group"`
	ForceDestroy    types.Bool   `tfsdk:"force_destroy"`
	VolumeID        types.String `tfsdk:"volume_id"`
	FullName        types.String `tfsdk:"full_name"`
	VolumeType      types.String `tfsdk:"volume_type"`
	StorageLocation types.String `tfsdk:"storage_location"`
	StoragePath     types.String `tfsdk:"storage_path"`
	ReadOnly        types.Bool   `tfsdk:"read_only"`
	CreatedAt       types.String `tfsdk:"created_at"`
	CreatedBy       types.String `tfsdk:"created_by"`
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
			"(a managed volume that holds files also needs `force_destroy = true`, and its files are deleted; an external " +
			"volume's files stay in its storage location)."}
	resp.Schema = schema.Schema{
		// Version 1 added volume_type, storage_location and storage_path.
		Version: 1,
		MarkdownDescription: "A volume (a folder of files) in a schema. A `MANAGED` volume's files are stored by the service; an " +
			"`EXTERNAL` volume sits over `storage_path` below a `cidp_storage_location`, and its files belong to whoever writes them " +
			"there (needs `data.admin`, or a workspace administrator whose group holds `CREATE EXTERNAL VOLUME` on the location). " +
			"The v1 API has no volume update: a change to `workspace`, `catalog`, `schema` or `name` replaces the volume, and a " +
			"change to any other attribute but `force_destroy` fails the plan, so that an edit never deletes files. Destroying " +
			"(or replacing) a managed volume that holds files fails unless `force_destroy = true`; an external volume is destroyed " +
			"without its files.",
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
				MarkdownDescription: "Delete a managed volume with its files on destroy. Default `false`: a managed volume with files is " +
					"not destroyed. An external volume does not need it: its files stay in the storage location.",
			},
			"volume_id": schema.StringAttribute{MarkdownDescription: "Service-assigned UUID of the volume.", Computed: true, PlanModifiers: keep},
			"full_name": schema.StringAttribute{MarkdownDescription: "`catalog.schema.volume`.", Computed: true, PlanModifiers: keep},
			"volume_type": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("MANAGED"),
				MarkdownDescription: "`MANAGED` (default: the service stores the files) or `EXTERNAL` (over `storage_path` below " +
					"`storage_location`). Fixed at create.",
				Validators:    []validator.String{stringvalidator.OneOf("MANAGED", "EXTERNAL")},
				PlanModifiers: []planmodifier.String{imm},
			},
			"storage_location": schema.StringAttribute{
				Optional: true, MarkdownDescription: "`EXTERNAL` only: name of the storage location the volume sits under. Fixed at create.",
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 40)},
				PlanModifiers: []planmodifier.String{imm},
			},
			"storage_path": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "`EXTERNAL` only: the folders below the storage location, such as `landing/orders`, without a " +
					"leading or trailing `/`. It must not overlap a catalog, schema or other volume. Fixed at create.",
				Validators: []validator.String{
					stringvalidator.LengthAtMost(500),
					stringvalidator.RegexMatches(storagePathRE, "must be folders of letters, digits, _, - and . separated by /, without a leading or trailing /"),
				},
				PlanModifiers: []planmodifier.String{imm},
			},
			"read_only":  schema.BoolAttribute{MarkdownDescription: "True when the catalog is bound read-only to this workspace.", Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"created_at": schema.StringAttribute{MarkdownDescription: "When the volume was created (RFC 3339).", Computed: true, PlanModifiers: keep},
			"created_by": schema.StringAttribute{MarkdownDescription: "Principal that created the volume.", Computed: true, PlanModifiers: keep},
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
	m.StorageLocation = optString(in.StorageLocation)
	m.StoragePath = optString(in.StoragePath)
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
		client.VolumeCreate{Name: plan.Name.ValueString(), Comment: strPtr(plan.Comment), OwnerGroup: strPtr(plan.OwnerGroup),
			VolumeType: plan.VolumeType.ValueString(), StorageLocation: strPtr(plan.StorageLocation), StoragePath: strPtr(plan.StoragePath)})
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
	// The v1 delete always needs `confirm` and drops a managed volume's files
	// with it; the guard that keeps data (TF-5) is therefore done here. An
	// external volume's files are not deleted (they are the producer's), so
	// it needs no guard.
	if !state.ForceDestroy.ValueBool() && state.VolumeType.ValueString() != "EXTERNAL" {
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

// ValidateConfig: an EXTERNAL volume needs storage_location and storage_path;
// a MANAGED one takes neither.
func (r *volumeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var vt, loc, p types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("volume_type"), &vt)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("storage_location"), &loc)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("storage_path"), &p)...)
	if resp.Diagnostics.HasError() || vt.IsUnknown() {
		return
	}
	if vt.ValueString() == "EXTERNAL" {
		for a, v := range map[string]types.String{"storage_location": loc, "storage_path": p} {
			if v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(a), "Missing "+a,
					"An EXTERNAL volume needs storage_location and storage_path.")
			}
		}
		return
	}
	for a, v := range map[string]types.String{"storage_location": loc, "storage_path": p} {
		if !v.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(a), "Unexpected "+a,
				a+" is for an EXTERNAL volume: set volume_type = \"EXTERNAL\", or remove it.")
		}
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

// volumeModelV0 is the state before volume_type, storage_location and
// storage_path (schema version 0).
type volumeModelV0 struct {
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
	ReadOnly     types.Bool   `tfsdk:"read_only"`
	CreatedAt    types.String `tfsdk:"created_at"`
	CreatedBy    types.String `tfsdk:"created_by"`
}

// volumeSchemaV0 is the current schema without the version 1 attributes.
func (r *volumeResource) volumeSchemaV0(ctx context.Context) *schema.Schema {
	var cur resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &cur)
	attrs := map[string]schema.Attribute{}
	for k, v := range cur.Schema.Attributes {
		if k != "volume_type" && k != "storage_location" && k != "storage_path" {
			attrs[k] = v
		}
	}
	return &schema.Schema{Attributes: attrs}
}

// UpgradeState: every volume made before version 1 is MANAGED, so that a plan
// without refresh (-refresh=false) does not read the new volume_type as a
// change from null to MANAGED, which the immutable check would refuse.
func (r *volumeResource) UpgradeState(ctx context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			PriorSchema: r.volumeSchemaV0(ctx),
			StateUpgrader: func(ctx context.Context, req resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				var old volumeModelV0
				resp.Diagnostics.Append(req.State.Get(ctx, &old)...)
				if resp.Diagnostics.HasError() {
					return
				}
				resp.Diagnostics.Append(resp.State.Set(ctx, volumeModel{
					ID: old.ID, Workspace: old.Workspace, Catalog: old.Catalog, Schema: old.Schema, Name: old.Name,
					Comment: old.Comment, OwnerGroup: old.OwnerGroup, ForceDestroy: old.ForceDestroy,
					VolumeID: old.VolumeID, FullName: old.FullName, ReadOnly: old.ReadOnly,
					CreatedAt: old.CreatedAt, CreatedBy: old.CreatedBy,
					VolumeType:      types.StringValue("MANAGED"),
					StorageLocation: types.StringNull(), StoragePath: types.StringNull(),
				})...)
			},
		},
	}
}
