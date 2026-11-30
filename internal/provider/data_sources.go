package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

// The list data sources share one implementation: a few string inputs
// (the parent path), and a computed list of flat objects. Each follows the
// list cursor to the end.

type listDS struct {
	c       *client.Client
	name    string // type name suffix
	desc    string
	inputs  []listInput
	listKey string // the computed list attribute
	item    map[string]attr.Type
	docs    map[string]string // description per item field
	fetch   func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error)
}

type listInput struct {
	name, desc string
	required   bool
}

var _ datasource.DataSourceWithConfigure = (*listDS)(nil)

func (d *listDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + d.name
}

func (d *listDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := map[string]schema.Attribute{}
	for _, in := range d.inputs {
		attrs[in.name] = schema.StringAttribute{Required: in.required, Optional: !in.required, MarkdownDescription: in.desc}
	}
	nested := map[string]schema.Attribute{}
	for k, t := range d.item {
		desc := d.docs[k]
		switch {
		case t.Equal(str):
			nested[k] = schema.StringAttribute{Computed: true, MarkdownDescription: desc}
		case t.Equal(boo):
			nested[k] = schema.BoolAttribute{Computed: true, MarkdownDescription: desc}
		case t.Equal(num):
			nested[k] = schema.Int64Attribute{Computed: true, MarkdownDescription: desc}
		default:
			nested[k] = schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: desc}
		}
	}
	attrs[d.listKey] = schema.ListNestedAttribute{
		Computed:            true,
		NestedObject:        schema.NestedAttributeObject{Attributes: nested},
		MarkdownDescription: "One entry per " + d.listKey[:len(d.listKey)-1] + ".",
	}
	resp.Schema = schema.Schema{MarkdownDescription: d.desc, Attributes: attrs}
}

func (d *listDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.c = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *listDS) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	in := map[string]string{}
	for _, i := range d.inputs {
		var v types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(i.name), &v)...)
		in[i.name] = v.ValueString()
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(i.name), v)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	rows, err := d.fetch(ctx, d.c, in)
	if err != nil {
		addAPIError(&resp.Diagnostics, "list", d.listKey, err)
		return
	}
	ot := types.ObjectType{AttrTypes: d.item}
	elems := make([]attr.Value, 0, len(rows))
	for _, r := range rows {
		o, diags := types.ObjectValue(d.item, r)
		resp.Diagnostics.Append(diags...)
		elems = append(elems, o)
	}
	list, diags := types.ListValue(ot, elems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(d.listKey), list)...)
}

var (
	str  = types.StringType
	boo  = types.BoolType
	num  = types.Int64Type
	strs = types.ListType{ElemType: types.StringType}
)

func sv(s string) attr.Value  { return types.StringValue(s) }
func ov(p *string) attr.Value { return optString(p) }
func bv(b bool) attr.Value    { return types.BoolValue(b) }
func nv(n int) attr.Value     { return types.Int64Value(int64(n)) }
func lv(in []string) attr.Value {
	e := make([]attr.Value, 0, len(in))
	for _, s := range in {
		e = append(e, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, e)
}

func NewWorkspacesDataSource() datasource.DataSource {
	return &listDS{
		name: "workspaces", listKey: "workspaces",
		desc:   "The workspaces the provider's principal can see, optionally filtered by `external_id`.",
		inputs: []listInput{{name: "external_id", desc: "Only workspaces with this external ID."}},
		item: map[string]attr.Type{
			"slug": str, "display_name": str, "home_catalog": str, "default_catalog": str,
			"default_schema": str, "status": str, "viewer_groups": strs, "admin_group": str, "external_id": str,
		},
		docs: map[string]string{
			"slug": "URL name of the workspace.", "display_name": "Name shown in the portal.",
			"home_catalog":    "The catalog created with the workspace.",
			"default_catalog": "Catalog that runs, notebooks and jobs start in when they name none; null means the home catalog.",
			"default_schema":  "Schema that unqualified table names resolve to.", "status": "Lifecycle state, for example `active`.",
			"viewer_groups": "Groups that can see the workspace.", "admin_group": "Group that administers the workspace.",
			"external_id": "Your own reference for the workspace.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListWorkspaces(ctx, in["external_id"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, w := range l {
				out = append(out, map[string]attr.Value{
					"slug": sv(w.Slug), "display_name": sv(w.DisplayName), "home_catalog": sv(w.HomeCatalog),
					"default_catalog": ov(w.DefaultCatalog), "default_schema": sv(w.DefaultSchema), "status": sv(w.Status),
					"viewer_groups": lv(w.ViewerGroups), "admin_group": ov(w.AdminGroup), "external_id": ov(w.ExternalID),
				})
			}
			return out, err
		},
	}
}

func NewCatalogsDataSource() datasource.DataSource {
	return &listDS{
		name: "catalogs", listKey: "catalogs",
		desc: "The catalogs the provider's principal can see.",
		item: map[string]attr.Type{
			"name": str, "isolation": str, "comment": str, "owner_group": str, "home_workspace": str, "storage_location": str,
		},
		docs: map[string]string{
			"name": "Catalog name.", "isolation": "`open` (any workspace may use it) or `isolated` (only bound workspaces).",
			"comment": "Free-text description.", "owner_group": "Group that owns the catalog.",
			"home_workspace":   "Workspace whose home catalog this is; null for a shared catalog.",
			"storage_location": "Registered storage location the catalog's data lives under, if one was chosen.",
		},
		fetch: func(ctx context.Context, c *client.Client, _ map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListCatalogs(ctx)
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"name": sv(x.Name), "isolation": sv(x.Isolation), "comment": ov(x.Comment), "owner_group": ov(x.OwnerGroup),
					"home_workspace": ov(x.HomeWorkspace), "storage_location": ov(x.StorageLocation),
				})
			}
			return out, err
		},
	}
}

func NewStorageLocationsDataSource() datasource.DataSource {
	return &listDS{
		name: "storage_locations", listKey: "storage_locations",
		desc: "The registered storage locations (needs `data.admin`).",
		item: map[string]attr.Type{"name": str, "url": str, "comment": str, "catalogs": num, "schemas": num},
		docs: map[string]string{
			"name": "Location name.", "url": "`s3://bucket[/prefix]`.", "comment": "Free-text description.",
			"catalogs": "Number of catalogs under the location.", "schemas": "Number of schemas under the location.",
		},
		fetch: func(ctx context.Context, c *client.Client, _ map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListStorageLocations(ctx)
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"name": sv(x.Name), "url": sv(x.URL), "comment": ov(x.Comment), "catalogs": nv(x.Catalogs), "schemas": nv(x.Schemas),
				})
			}
			return out, err
		},
	}
}

func NewSchemasDataSource() datasource.DataSource {
	return &listDS{
		name: "schemas", listKey: "schemas",
		desc: "The schemas in a catalog, as seen from a workspace.",
		inputs: []listInput{
			{name: "workspace", desc: "Workspace slug.", required: true},
			{name: "catalog", desc: "Catalog name.", required: true},
		},
		item: map[string]attr.Type{"name": str, "full_name": str, "location_name": str},
		docs: map[string]string{
			"name": "Schema name.", "full_name": "`catalog.schema`.",
			"location_name": "Registered storage location of the schema's own, or null when it sits under the catalog.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListSchemas(ctx, in["workspace"], in["catalog"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"name": sv(x.Name), "full_name": sv(x.FullName), "location_name": ov(x.LocationName),
				})
			}
			return out, err
		},
	}
}

func NewVolumesDataSource() datasource.DataSource {
	return &listDS{
		name: "volumes", listKey: "volumes",
		desc: "The volumes in a schema.",
		inputs: []listInput{
			{name: "workspace", desc: "Workspace slug.", required: true},
			{name: "catalog", desc: "Catalog name.", required: true},
			{name: "schema", desc: "Schema name.", required: true},
		},
		item: map[string]attr.Type{
			"name": str, "full_name": str, "volume_id": str, "volume_type": str, "storage_location": str, "storage_path": str, "comment": str, "owner_group": str, "read_only": boo,
		},
		docs: map[string]string{
			"name": "Volume name.", "full_name": "`catalog.schema.volume`.", "volume_id": "Service-assigned UUID.",
			"volume_type":      "`MANAGED` (the service stores the files) or `EXTERNAL` (over `storage_path` below `storage_location`).",
			"storage_location": "`EXTERNAL` only: the storage location the volume sits under.", "storage_path": "`EXTERNAL` only: the folders below the storage location.", "comment": "Free-text description.",
			"owner_group": "Group that owns the volume.", "read_only": "True when the catalog is bound read-only to this workspace.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListVolumes(ctx, in["workspace"], in["catalog"], in["schema"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"name": sv(x.Name), "full_name": sv(x.FullName), "volume_id": sv(x.VolumeID), "volume_type": sv(x.VolumeType), "storage_location": ov(x.StorageLocation), "storage_path": ov(x.StoragePath),
					"comment": ov(x.Comment), "owner_group": ov(x.OwnerGroup), "read_only": bv(x.ReadOnly),
				})
			}
			return out, err
		},
	}
}

func NewProjectsDataSource() datasource.DataSource {
	return &listDS{
		name: "projects", listKey: "projects",
		desc:   "The projects in a workspace.",
		inputs: []listInput{{name: "workspace", desc: "Workspace slug.", required: true}},
		item: map[string]attr.Type{
			"slug": str, "name": str, "description": str, "owner_group": str, "git_url": str, "default_branch": str, "type": str,
		},
		docs: map[string]string{
			"slug": "URL name of the project.", "name": "Display name.", "description": "Free-text description.",
			"owner_group": "Group that owns the project.", "git_url": "Remote Git repository, or null for a hosted repository.",
			"default_branch": "Default Git branch.", "type": "How the project was created, `blank` unless from a template.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListProjects(ctx, in["workspace"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"slug": sv(x.Slug), "name": sv(x.Name), "description": sv(x.Description), "owner_group": ov(x.OwnerGroup),
					"git_url": ov(x.GitURL), "default_branch": sv(x.DefaultBranch), "type": sv(x.Type),
				})
			}
			return out, err
		},
	}
}

func NewJobsDataSource() datasource.DataSource {
	return &listDS{
		name: "jobs", listKey: "jobs",
		desc: "The deployed jobs of a project.",
		inputs: []listInput{
			{name: "workspace", desc: "Workspace slug.", required: true},
			{name: "project", desc: "Project slug.", required: true},
		},
		item: map[string]attr.Type{
			"name": str, "enabled": boo, "deployed": boo, "disabled_reason": str, "schedule": str, "run_as": str,
		},
		docs: map[string]string{
			"name": "Job name as deployed.", "enabled": "Whether the job runs on its schedule and triggers.",
			"deployed":        "Whether the job is deployed.",
			"disabled_reason": "Why the service holds the job disabled, if it does (for example, the project has no job principal yet).",
			"schedule":        "Cron schedule, or null.", "run_as": "Principal the job runs as.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListJobs(ctx, in["workspace"], in["project"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{
					"name": sv(x.Name), "enabled": bv(x.Enabled), "deployed": bv(x.Deployed),
					"disabled_reason": ov(x.DisabledReason), "schedule": ov(x.Schedule), "run_as": sv(x.RunAs),
				})
			}
			return out, err
		},
	}
}

func NewCatalogBindingsDataSource() datasource.DataSource {
	return &listDS{
		name: "catalog_bindings", listKey: "bindings",
		desc:   "The workspaces a catalog is bound to.",
		inputs: []listInput{{name: "catalog", desc: "Catalog name.", required: true}},
		item:   map[string]attr.Type{"workspace": str, "binding": str},
		docs: map[string]string{
			"workspace": "Slug of the bound workspace.", "binding": "`read_write` or `read_only`.",
		},
		fetch: func(ctx context.Context, c *client.Client, in map[string]string) ([]map[string]attr.Value, error) {
			l, err := c.ListCatalogBindings(ctx, in["catalog"])
			out := make([]map[string]attr.Value, 0, len(l))
			for _, x := range l {
				out = append(out, map[string]attr.Value{"workspace": sv(x.Workspace), "binding": sv(x.Binding)})
			}
			return out, err
		},
	}
}
