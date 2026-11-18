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
	_ resource.ResourceWithConfigure   = (*catalogBindingResource)(nil)
	_ resource.ResourceWithImportState = (*catalogBindingResource)(nil)
)

// NewCatalogBindingResource: cidp_catalog_binding over
// PUT/DELETE /catalogs/{c}/bindings/{workspace}. There is no single-binding
// GET, so it is read from the list and written without If-Match (the
// service answers 400 to If-Match on a path with no GET).
func NewCatalogBindingResource() resource.Resource { return &catalogBindingResource{} }

type catalogBindingResource struct{ c *client.Client }

type catalogBindingModel struct {
	ID        types.String `tfsdk:"id"`
	Catalog   types.String `tfsdk:"catalog"`
	Workspace types.String `tfsdk:"workspace"`
	Binding   types.String `tfsdk:"binding"`
}

func (r *catalogBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalog_binding"
}

func (r *catalogBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Binds a catalog to a workspace, read-write or read-only.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`catalog/workspace`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"catalog":   schema.StringAttribute{MarkdownDescription: "Name of the catalog to bind. Changing it replaces the binding.", Required: true, PlanModifiers: replace},
			"workspace": schema.StringAttribute{Required: true, MarkdownDescription: "Workspace slug.", PlanModifiers: replace},
			"binding": schema.StringAttribute{
				Required: true, MarkdownDescription: "`read_write` or `read_only`. Changes in place.",
				Validators: []validator.String{stringvalidator.OneOf("read_write", "read_only")},
			},
		},
	}
}

func (r *catalogBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *catalogBindingModel) what() string {
	return "binding of catalog " + m.Catalog.ValueString() + " to workspace " + m.Workspace.ValueString()
}

func (r *catalogBindingResource) put(ctx context.Context, m *catalogBindingModel, d *diagsT) bool {
	b, err := r.c.PutCatalogBinding(ctx, m.Catalog.ValueString(), m.Workspace.ValueString(), m.Binding.ValueString())
	if err != nil {
		addAPIError(d, "write", m.what(), err)
		return false
	}
	m.ID = types.StringValue(m.Catalog.ValueString() + "/" + m.Workspace.ValueString())
	m.Binding = types.StringValue(b.Binding)
	return true
}

func (r *catalogBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan catalogBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.put(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *catalogBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state catalogBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := r.c.ListCatalogBindings(ctx, state.Catalog.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(&resp.Diagnostics, "read", state.what(), err)
		return
	}
	for _, b := range list {
		if b.Workspace == state.Workspace.ValueString() {
			state.ID = types.StringValue(state.Catalog.ValueString() + "/" + b.Workspace)
			state.Binding = types.StringValue(b.Binding)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *catalogBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan catalogBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.put(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *catalogBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state catalogBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.c.DeleteCatalogBinding(ctx, state.Catalog.ValueString(), state.Workspace.ValueString())
	if err = ignoreNotFound(err); err != nil {
		addAPIError(&resp.Diagnostics, "remove", state.what(), err)
	}
}

func (r *catalogBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "catalog/workspace")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("catalog"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace"), parts[1])...)
}
