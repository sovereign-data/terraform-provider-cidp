// Package provider implements the cidp Terraform provider over the
// stable operations of the CIDP data API v1.
package provider

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

// Environment variables, named as in the Python SDK (cidp_sdk).
const (
	EnvHost         = "CIDP_HOST"
	EnvClientID     = "CIDP_CLIENT_ID"
	EnvClientSecret = "CIDP_CLIENT_SECRET" // #nosec G101 -- an env var name, not a secret
	EnvCACertFile   = "CIDP_CA_CERT_FILE"
	EnvInsecure     = "CIDP_INSECURE"
	EnvTimeout      = "CIDP_TIMEOUT"
)

// Variables that would mean a password grant. They are refused, never read
// for their value (TF-3).
var passwordEnv = []string{"CIDP_USERNAME", "CIDP_PASSWORD"}

var _ provider.Provider = (*cidpProvider)(nil)

type cidpProvider struct {
	version string
}

type providerModel struct {
	Host           types.String `tfsdk:"host"`
	ClientID       types.String `tfsdk:"client_id"`
	CACertFile     types.String `tfsdk:"ca_cert_file"`
	Insecure       types.Bool   `tfsdk:"insecure"`
	TimeoutSeconds types.Int64  `tfsdk:"timeout_seconds"`
}

// New returns the provider factory used by main and the tests.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &cidpProvider{version: version} }
}

func (p *cidpProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "cidp"
	resp.Version = p.version
}

func (p *cidpProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the Cloud Independent Data Platform (CIDP) through the stable operations of its data API v1 " +
			"(`/api/data/v1`). The provider signs in as a **service principal** with the OAuth2 client-credentials " +
			"grant; username/password sign-in is not supported.\n\n" +
			"The client secret is read from the `" + EnvClientSecret + "` environment variable only, so it never " +
			"appears in configuration, plans or state.",
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Base URL of the portal, e.g. `https://portal.example.com` (no path; the provider adds " +
					"`" + client.BasePath + "`). Defaults to `" + EnvHost + "`. Must be `https` unless the host is loopback.",
			},
			"client_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Client id of the service principal. Defaults to `" + EnvClientID + "`. The data service's own account (`" + client.ForbiddenClientID + "`) is refused.",
			},
			"ca_cert_file": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "PEM file with extra CA certificates to trust, added to the system pool. Defaults to `" + EnvCACertFile + "`.",
			},
			"insecure": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Skip TLS certificate verification. Development only. Defaults to `" + EnvInsecure + "`, else `false`.",
			},
			"timeout_seconds": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Timeout of one HTTP request in seconds. Defaults to `" + EnvTimeout + "`, else 60.",
			},
		},
	}
}

func (p *cidpProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, name := range passwordEnv {
		if _, set := os.LookupEnv(name); set {
			resp.Diagnostics.AddError("Username/password sign-in is not supported",
				name+" is set. This provider authenticates only as a service principal with OAuth2 client credentials ("+
					EnvClientID+" and "+EnvClientSecret+"); a password grant would put a person's password in Terraform's "+
					"variables or state. Unset "+name+".")
		}
	}

	for attr, v := range map[string]types.String{"host": cfg.Host, "client_id": cfg.ClientID, "ca_cert_file": cfg.CACertFile} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(attr), "Unknown provider attribute",
				attr+" must be known when the provider is configured; do not derive it from a resource that is not yet created.")
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	host := resolveString(cfg.Host, EnvHost, "")
	clientID := resolveString(cfg.ClientID, EnvClientID, "")
	secret := os.Getenv(EnvClientSecret)
	if host == "" {
		resp.Diagnostics.AddAttributeError(path.Root("host"), "Missing host", "Set host or "+EnvHost+".")
	}
	if clientID == "" {
		resp.Diagnostics.AddAttributeError(path.Root("client_id"), "Missing client id", "Set client_id or "+EnvClientID+".")
	}
	if secret == "" {
		resp.Diagnostics.AddError("Missing client secret",
			"Set the "+EnvClientSecret+" environment variable. The secret is read from the environment only, so it never lands in configuration or state.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	insecure := resolveBool(cfg.Insecure, EnvInsecure, false)
	if insecure {
		resp.Diagnostics.AddWarning("TLS verification disabled",
			"insecure = true skips certificate verification; the client secret and tokens can be intercepted. Use ca_cert_file instead.")
	}
	timeout := resolveInt(cfg.TimeoutSeconds, EnvTimeout, 60)

	c, err := client.New(ctx, client.Config{
		Host:         host,
		ClientID:     clientID,
		ClientSecret: secret,
		CACertFile:   resolveString(cfg.CACertFile, EnvCACertFile, ""),
		Insecure:     insecure,
		Timeout:      time.Duration(timeout) * time.Second,
		UserAgent:    "terraform-provider-cidp/" + p.version + " (+" + req.TerraformVersion + ")",
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to configure the cidp provider", err.Error())
		return
	}
	tflog.Info(ctx, "configured cidp provider", map[string]any{
		"host": host, "service_version": c.Info.ServiceVersion, "api_version": c.Info.APIVersion,
	})
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *cidpProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewWorkspaceResource,
		NewCatalogResource,
		NewCatalogBindingResource,
		NewStorageLocationResource,
		NewStorageLocationGrantResource,
		NewSchemaResource,
		NewVolumeResource,
		NewGrantResource,
		NewProjectResource,
		NewProjectPrincipalResource,
		NewJobResource,
	}
}

func (p *cidpProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewWorkspacesDataSource,
		NewCatalogsDataSource,
		NewCatalogBindingsDataSource,
		NewStorageLocationsDataSource,
		NewSchemasDataSource,
		NewVolumesDataSource,
		NewProjectsDataSource,
		NewJobsDataSource,
	}
}

func resolveString(v types.String, env, def string) string {
	if !v.IsNull() && !v.IsUnknown() && v.ValueString() != "" {
		return v.ValueString()
	}
	if s := os.Getenv(env); s != "" {
		return s
	}
	return def
}

func resolveBool(v types.Bool, env string, def bool) bool {
	if !v.IsNull() && !v.IsUnknown() {
		return v.ValueBool()
	}
	if s := os.Getenv(env); s != "" {
		if b, err := strconv.ParseBool(s); err == nil {
			return b
		}
	}
	return def
}

func resolveInt(v types.Int64, env string, def int64) int64 {
	if !v.IsNull() && !v.IsUnknown() && v.ValueInt64() > 0 {
		return v.ValueInt64()
	}
	if s := os.Getenv(env); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return def
}
