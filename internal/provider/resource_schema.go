package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*schemaResource)(nil)
	_ resource.ResourceWithImportState = (*schemaResource)(nil)
)

// NewSchemaResource: cidp_schema over /workspaces/{ws}/catalogs/{c}/schemas.
func NewSchemaResource() resource.Resource { return &schemaResource{} }

type schemaResource struct{ c *client.Client }

type schemaModel struct {
	ID           types.String `tfsdk:"id"`
	Workspace    types.String `tfsdk:"workspace"`
	Catalog      types.String `tfsdk:"catalog"`
	Name         types.String `tfsdk:"name"`
	LocationName types.String `tfsdk:"location_name"`
	FullName     types.String `tfsdk:"full_name"`
	StorageRoot  types.String `tfsdk:"storage_root"`
	ForceDestroy types.Bool   `tfsdk:"force_destroy"`
}

func (r *schemaResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schema"
}

func (r *schemaResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A schema (namespace) in a catalog, reached through a workspace the catalog is bound to. " +
			"Destroying a schema that still holds tables fails with the service's refusal unless `force_destroy = true`.",
		Attributes: map[string]schema.Attribute{
			"id":        schema.StringAttribute{Computed: true, MarkdownDescription: "`workspace/catalog/name`.", PlanModifiers: keep},
			"workspace": schema.StringAttribute{Required: true, MarkdownDescription: "Workspace slug.", PlanModifiers: replace},
			"catalog":   schema.StringAttribute{Required: true, MarkdownDescription: "Catalog name.", PlanModifiers: replace},
			"name":      schema.StringAttribute{Required: true, MarkdownDescription: "Schema name.", PlanModifiers: replace},
			"location_name": schema.StringAttribute{
				Optional: true, MarkdownDescription: "Storage location to put the schema's data under (else the catalog's). " +
					"Fixed at create: a change fails the plan rather than replacing the schema, which would drop its tables.",
				PlanModifiers: []planmodifier.String{immutable{identity: []string{"workspace", "catalog", "name"},
					hint: "To recreate the schema elsewhere, run `terraform taint <address>`, then apply (a schema with tables also needs `force_destroy = true`, and its tables are dropped)."}},
			},
			"full_name":    schema.StringAttribute{Computed: true, MarkdownDescription: "`catalog.schema`.", PlanModifiers: keep},
			"storage_root": schema.StringAttribute{MarkdownDescription: "Storage path of the schema's tables when `location_name` is set; null when the schema sits under the catalog.", Computed: true, PlanModifiers: keep},
			"force_destroy": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Drop the schema together with its tables on destroy. Default `false`: the service " +
					"refuses to drop a schema that holds tables and the apply fails with its message.",
			},
		},
	}
}

func (r *schemaResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *schemaModel) fill(in *client.SchemaInfo) {
	m.ID = types.StringValue(m.Workspace.ValueString() + "/" + m.Catalog.ValueString() + "/" + in.Name)
	m.Name = types.StringValue(in.Name)
	m.LocationName = optString(in.LocationName)
	m.FullName = types.StringValue(in.FullName)
	m.StorageRoot = optString(in.StorageRoot)
}

func (m *schemaModel) what() string {
	return "schema " + m.Catalog.ValueString() + "." + m.Name.ValueString()
}

func (r *schemaResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan schemaModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, res, err := r.c.CreateSchema(ctx, plan.Workspace.ValueString(), plan.Catalog.ValueString(),
		client.SchemaCreate{Name: plan.Name.ValueString(), LocationName: strPtr(plan.LocationName)})
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", plan.what(), err)
		return
	}
	plan.fill(s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

func (r *schemaResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state schemaModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, res, err := r.c.GetSchema(ctx, state.Workspace.ValueString(), state.Catalog.ValueString(), state.Name.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	state.fill(s)
	if state.ForceDestroy.IsNull() {
		state.ForceDestroy = types.BoolValue(false) // after import
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(setETag(ctx, resp.Private, res.ETag)...)
}

// Update only ever changes force_destroy (everything else replaces).
func (r *schemaResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan schemaModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *schemaResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state schemaModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.DeleteSchema(ctx, state.Workspace.ValueString(), state.Catalog.ValueString(), state.Name.ValueString(),
		getETag(ctx, req.Private), state.ForceDestroy.ValueBool())
	if err = ignoreNotFound(err); err != nil {
		if !state.ForceDestroy.ValueBool() && errors.Is(err, client.ErrConflict) {
			resp.Diagnostics.AddError("The service refused to destroy "+state.what(),
				err.Error()+"\n\nEmpty the schema first, or set force_destroy = true, apply, and destroy again "+
					"to drop it together with its tables.")
			return
		}
		addAPIError(&resp.Diagnostics, "destroy", state.what(), err)
	}
}

func (r *schemaResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 3, "workspace/catalog/schema")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("catalog"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), parts[2])...)
}
