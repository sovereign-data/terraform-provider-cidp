package provider

import (
	"context"
	"regexp"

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
	_ resource.ResourceWithConfigure   = (*storageLocationResource)(nil)
	_ resource.ResourceWithImportState = (*storageLocationResource)(nil)
)

// NewStorageLocationResource: cidp_storage_location over /storage-locations
// (data.admin). There is no single-location GET, so it is read from the list
// and written without If-Match (as cidp_catalog_binding).
func NewStorageLocationResource() resource.Resource { return &storageLocationResource{} }

type storageLocationResource struct{ c *client.Client }

type storageLocationModel struct {
	ID      types.String `tfsdk:"id"`
	Name    types.String `tfsdk:"name"`
	URL     types.String `tfsdk:"url"`
	Comment types.String `tfsdk:"comment"`
}

// The service's patterns (portal_data/storage_locations.py), so that a bad
// name or URL fails the plan rather than the apply.
var (
	storageLocationNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	storageLocationURLRE  = regexp.MustCompile(`^s3://([a-z0-9][a-z0-9.-]{1,61}[a-z0-9])((?:/[A-Za-z0-9_.-]+)*)$`)
)

func (r *storageLocationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_location"
}

func (r *storageLocationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// A replace would delete the location's grants with it, including those
	// made in the portal for other groups: a URL change fails the plan.
	imm := immutable{identity: []string{"name"}, hint: "Register the new URL as another storage location, move what sits under " +
		"this one, then remove it from the configuration."}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A storage location (needs `data.admin`): a registered S3 prefix that catalogs, schemas and external " +
			"volumes sit under. `comment` changes in place; `url` is fixed at create. The service refuses to delete a location " +
			"while a catalog, schema or external volume sits under it, and deletes the location's grants with it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: "The location name.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{
				Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				MarkdownDescription: "Location name: 2 to 40 lowercase letters, digits or `_`, starting with a letter. Changing it replaces the location.",
				Validators: []validator.String{stringvalidator.RegexMatches(storageLocationNameRE,
					"must be 2 to 40 lowercase letters, digits or _, starting with a letter")},
			},
			"url": schema.StringAttribute{
				Required: true, PlanModifiers: []planmodifier.String{imm},
				MarkdownDescription: "`s3://bucket` or `s3://bucket/prefix`, without a trailing `/`. It must not overlap another location. Fixed at create.",
				Validators: []validator.String{
					stringvalidator.LengthAtMost(500),
					stringvalidator.RegexMatches(storageLocationURLRE, "must be s3://bucket[/prefix] without a trailing /"),
				},
			},
			"comment": schema.StringAttribute{Optional: true, MarkdownDescription: "Free-text description. Changes in place.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 1000)}},
		},
	}
}

func (r *storageLocationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *storageLocationModel) fill(in *client.StorageLocationInfo) {
	m.ID = types.StringValue(in.Name)
	m.Name = types.StringValue(in.Name)
	m.URL = types.StringValue(in.URL)
	m.Comment = optString(in.Comment)
}

func (r *storageLocationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan storageLocationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.StorageLocationCreate{Name: plan.Name.ValueString(), URL: plan.URL.ValueString(), Comment: strPtr(plan.Comment)}
	loc, err := r.c.CreateStorageLocation(ctx, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", "storage location "+in.Name, err)
		return
	}
	plan.fill(loc)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *storageLocationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state storageLocationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	loc, err := r.c.GetStorageLocation(ctx, state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", "storage location "+state.Name.ValueString(), err)
		return
	}
	state.fill(loc)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *storageLocationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan storageLocationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Only comment changes in place; null clears it (sent as "").
	loc, err := r.c.UpdateStorageLocation(ctx, plan.Name.ValueString(), plan.Comment.ValueString())
	if err != nil {
		addAPIError(&resp.Diagnostics, "update", "storage location "+plan.Name.ValueString(), err)
		return
	}
	plan.fill(loc)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *storageLocationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state storageLocationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.c.DeleteStorageLocation(ctx, state.Name.ValueString())); err != nil {
		addAPIError(&resp.Diagnostics, "destroy", "storage location "+state.Name.ValueString(), err)
	}
}

func (r *storageLocationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("name"), req, resp)
}
