package provider

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/sovereign-data/terraform-provider-cidp/internal/fake"
)

// These tests run real `terraform` plans and applies (resource.UnitTest,
// no TF_ACC) against the in-process fake of the data service. They need a
// terraform binary on PATH.

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"cidp": providerserver.NewProtocol6WithError(New("test")()),
}

// setup starts a fake and points the provider at it through the environment.
func setup(t *testing.T) *fake.Server {
	t.Helper()
	srv := fake.New()
	t.Cleanup(srv.Close)
	t.Setenv(EnvHost, srv.URL)
	t.Setenv(EnvClientID, fake.ClientID)
	t.Setenv(EnvClientSecret, fake.ClientSecret)
	for _, n := range passwordEnv {
		t.Setenv(n, "") // make sure the developer's shell does not leak in
		unsetenv(t, n)
	}
	return srv
}

// re matches words in order across Terraform's line wrapping.
func re(words ...string) *regexp.Regexp {
	var q []string
	for _, w := range strings.Fields(strings.Join(words, " ")) {
		q = append(q, regexp.QuoteMeta(w))
	}
	return regexp.MustCompile(`(?s)` + strings.Join(q, `\s+`))
}

const wsConfig = `
provider "cidp" {}

resource "cidp_workspace" "ws" {
  slug          = "ws1"
  display_name  = %q
  viewer_groups = ["analysts"]
  admin_group   = "ws1-admins"
}
`

func ws(display string) string { return fmt.Sprintf(wsConfig, display) }

const schemaBlock = `
resource "cidp_schema" "raw" {
  workspace     = cidp_workspace.ws.slug
  catalog       = cidp_workspace.ws.home_catalog
  name          = "raw"
  force_destroy = %t
}
`

func withSchema(force bool) string { return ws("WS One") + fmt.Sprintf(schemaBlock, force) }

const schemaPath = "/workspaces/ws1/catalogs/ws1/schemas/raw"

func objectGone(srv *fake.Server, p string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if srv.Get(p) != nil {
			return fmt.Errorf("%s still exists in the service", p)
		}
		return nil
	}
}

func objectField(srv *fake.Server, p, k string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		o := srv.Get(p)
		if o == nil {
			return fmt.Errorf("%s does not exist", p)
		}
		if fmt.Sprint(o[k]) != fmt.Sprint(want) {
			return fmt.Errorf("%s.%s = %v, want %v", p, k, o[k], want)
		}
		return nil
	}
}

func TestWorkspaceAndSchemaLifecycle(t *testing.T) {
	srv := setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: withSchema(false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cidp_workspace.ws", "id", "ws1"),
					resource.TestCheckResourceAttr("cidp_workspace.ws", "home_catalog", "ws1"),
					resource.TestCheckResourceAttr("cidp_workspace.ws", "status", "active"),
					resource.TestCheckResourceAttr("cidp_schema.raw", "full_name", "ws1.raw"),
					objectField(srv, schemaPath, "name", "raw"),
				),
			},
			{ResourceName: "cidp_schema.raw", ImportState: true, ImportStateId: "ws1/ws1/raw",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"force_destroy"}},
			{Config: ws("WS One"), Check: objectGone(srv, schemaPath)},
		},
	})
}

// A create-only attribute fails the plan instead of planning a replace.
func TestImmutableFieldFailsPlan(t *testing.T) {
	setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: ws("WS One")},
			{Config: ws("Renamed"), ExpectError: re("cannot be changed in place")},
			// Removing an optional create-only attribute is a change too.
			{Config: strings.Replace(ws("WS One"), `admin_group   = "ws1-admins"`, ``, 1),
				ExpectError: re("cannot be changed in place")},
		},
	})
}

// TF2-1: a service older than the provider needs is refused, naming it.
func TestTF2_1_OlderServiceRefused(t *testing.T) {
	srv := setup(t)
	srv.ServiceVersions["catalog"] = "1.10"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      ws("WS One"),
			ExpectError: re("catalog: service has 1.10, provider needs >= 1.11"),
		}},
	})
}

// TF3-1: no username/password sign-in, by environment or by attribute.
func TestTF3_1_NoPasswordSignIn(t *testing.T) {
	setup(t)
	t.Setenv("CIDP_PASSWORD", "hunter2")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      ws("WS One"),
			ExpectError: re("Username/password sign-in is not supported"),
		}},
	})
}

func TestTF3_1_NoUsernameAttribute(t *testing.T) {
	setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      strings.Replace(ws("WS One"), `provider "cidp" {}`, `provider "cidp" { username = "me" }`, 1),
			ExpectError: re("Unsupported argument"),
		}},
	})
}

const catalogConfig = `
resource "cidp_catalog" "shared" {
  name        = "shared"
  owner_group = "data-admins"
  comment     = %q
}
`

// TF4-1: a change made outside Terraform shows up as a plan diff; a change
// made between plan and apply is a 412 reported as drift, not overwritten.
func TestTF4_1_DriftAndStalePlan(t *testing.T) {
	srv := setup(t)
	cfg := func(c string) string { return "provider \"cidp\" {}\n" + fmt.Sprintf(catalogConfig, c) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: cfg("first")},
			{
				PreConfig:          func() { srv.Mutate("/catalogs/shared", func(o map[string]any) { o["comment"] = "edited in the UI" }) },
				Config:             cfg("first"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: cfg("first"), Check: objectField(srv, "/catalogs/shared", "comment", "first")},
			{
				// Someone edits the comment between plan and apply: 412, the
				// plan is reported stale and their edit is kept.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.EditBeforeNextIfMatch = func(o map[string]any) { o["comment"] = "racing edit" }
					srv.Mu.Unlock()
				},
				Config:      cfg("second"),
				ExpectError: re("changed outside Terraform"),
			},
			{
				PreConfig: func() {
					// (Check does not run on an ExpectError step.)
					if c := srv.Get("/catalogs/shared")["comment"]; c != "racing edit" {
						t.Fatalf("the concurrent edit was overwritten: comment = %v", c)
					}
				},
				Config: cfg("second"),
				Check:  objectField(srv, "/catalogs/shared", "comment", "second"),
			},
			{
				// A tag change that does not touch the catalog's own fields
				// (here forced; in practice a binding) is retried, not failed.
				PreConfig: func() { srv.Mu.Lock(); srv.FailNextIfMatch = true; srv.Mu.Unlock() },
				Config:    cfg("third"),
				Check:     objectField(srv, "/catalogs/shared", "comment", "third"),
			},
		},
	})
}

// TF4-1: a keyed create whose response is lost is retried with the same
// Idempotency-Key and creates one object, not two.
func TestTF4_1_CreateOnceOnRetry(t *testing.T) {
	srv := setup(t)
	srv.FailAfterCommitOnce = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: ws("WS One"),
			Check: func(*terraform.State) error {
				if n := srv.Creates["/workspaces"]; n != 1 {
					return fmt.Errorf("workspace created %d times, want 1", n)
				}
				return nil
			},
		}},
	})
}

// TF5-1: destroying a schema that holds tables fails and keeps it; with
// force_destroy it is deleted.
func TestTF5_1_SchemaDestroyGuard(t *testing.T) {
	srv := setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: withSchema(false)},
			{
				PreConfig:   func() { srv.Mu.Lock(); srv.Tables[schemaPath] = 3; srv.Mu.Unlock() },
				Config:      ws("WS One"),
				ExpectError: re("refused to destroy"),
			},
			{Config: withSchema(true), Check: objectField(srv, schemaPath, "name", "raw")},
			{Config: ws("WS One"), Check: objectGone(srv, schemaPath)},
		},
	})
}

const volumeBlock = `
resource "cidp_volume" "landing" {
  workspace     = cidp_schema.raw.workspace
  catalog       = cidp_schema.raw.catalog
  schema        = cidp_schema.raw.name
  name          = "landing"
  force_destroy = %t
}
`

// A comment edit on a volume with files and force_destroy = true must not
// replace it (which would delete the files): it fails the plan.
func TestSchemaLocationChangeFailsPlan(t *testing.T) {
	srv := setup(t)
	sch := func(loc string) string {
		return ws("WS One") + strings.Replace(fmt.Sprintf(schemaBlock, true),
			`name          = "raw"`, `name          = "raw"
  location_name = `+loc, 1)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: sch("null")},
			{Config: sch(`"other"`), ExpectError: re("cannot be changed in place")},
			{
				PreConfig: func() {
					if srv.Creates["/workspaces/ws1/catalogs/ws1/schemas"] != 1 {
						t.Fatalf("the schema was replaced")
					}
				},
				Config: sch("null"), PlanOnly: true,
			},
		},
	})
}

func TestVolumeCommentChangeFailsPlan(t *testing.T) {
	srv := setup(t)
	vp := schemaPath + "/volumes/landing"
	vol := func(comment string) string {
		return withSchema(false) + strings.Replace(fmt.Sprintf(volumeBlock, true),
			`name          = "landing"`, `name          = "landing"
  comment       = "`+comment+`"`, 1)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: vol("one")},
			{
				PreConfig:   func() { srv.Mu.Lock(); srv.VolumeFiles[vp] = 2; srv.Mu.Unlock() },
				Config:      vol("two"),
				ExpectError: re("cannot be changed in place"),
			},
			{
				PreConfig: func() {
					if srv.Creates[schemaPath+"/volumes"] != 1 || srv.VolumeFiles[vp] != 2 {
						t.Fatalf("the volume was replaced")
					}
				},
				Config: vol("one"), PlanOnly: true,
			},
			{
				// The documented way to recreate it on purpose: a tainted
				// object is planned as new, so the check stands aside.
				Taint:  []string{"cidp_volume.landing"},
				Config: vol("two"),
				Check: func(*terraform.State) error {
					if n := srv.Creates[schemaPath+"/volumes"]; n != 2 {
						return fmt.Errorf("volume created %d times, want 2", n)
					}
					return nil
				},
			},
		},
	})
}

func TestVolumeDestroyGuard(t *testing.T) {
	srv := setup(t)
	vp := schemaPath + "/volumes/landing"
	vol := func(force bool) string { return withSchema(false) + fmt.Sprintf(volumeBlock, force) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: vol(false), Check: resource.TestCheckResourceAttr("cidp_volume.landing", "full_name", "ws1.raw.landing")},
			{
				PreConfig:   func() { srv.Mu.Lock(); srv.VolumeFiles[vp] = 2; srv.Mu.Unlock() },
				Config:      withSchema(false),
				ExpectError: re("Refusing to destroy volume"),
			},
			{
				PreConfig: func() {
					if srv.Get(vp) == nil || srv.Creates[schemaPath+"/volumes"] != 1 {
						t.Fatalf("the refused destroy did not keep the volume")
					}
				},
				Config: vol(true),
				Check: func(*terraform.State) error {
					if n := srv.Creates[schemaPath+"/volumes"]; n != 1 {
						return fmt.Errorf("volume created %d times, want 1 (re-created instead of kept)", n)
					}
					return nil
				},
			},
			{Config: withSchema(false), Check: objectGone(srv, vp)},
		},
	})
}

const grantBlock = `
resource "cidp_grant" "analysts" {
  workspace      = cidp_workspace.ws.slug
  securable_type = "catalog"
  full_name      = cidp_workspace.ws.home_catalog
  principal      = "analysts"
  privileges     = [%s]
}
`

func TestGrant(t *testing.T) {
	srv := setup(t)
	pp := "/workspaces/ws1/permissions/catalog/ws1"
	g := func(privs string) string { return ws("WS One") + fmt.Sprintf(grantBlock, privs) }
	privsOf := func(principal string) []string {
		o := srv.Get(pp)
		var out []string
		for _, a := range o["privilege_assignments"].([]any) {
			am := a.(map[string]any)
			if am["principal"] == principal {
				for _, v := range am["privileges"].([]any) {
					out = append(out, v.(string))
				}
			}
		}
		return out
	}
	want := func(principal string, privs ...string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			got := strings.Join(privsOf(principal), ",")
			if got != strings.Join(privs, ",") {
				return fmt.Errorf("%s has %q, want %q", principal, got, strings.Join(privs, ","))
			}
			return nil
		}
	}
	addOutside := func(principal, priv string) {
		srv.Mutate(pp, func(o map[string]any) {
			o["privilege_assignments"] = append(o["privilege_assignments"].([]any),
				map[string]any{"principal": principal, "privileges": []any{priv}, "inherited_from": nil})
		})
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: g(`"USE CATALOG", "SELECT"`), Check: want("analysts", "SELECT", "USE CATALOG")},
			{
				// Another principal is left alone; an extra privilege for
				// ours shows as drift.
				PreConfig:          func() { addOutside("engineers", "MODIFY"); addOutside("analysts", "MODIFY") },
				Config:             g(`"USE CATALOG", "SELECT"`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: g(`"USE CATALOG"`), Check: resource.ComposeTestCheckFunc(
				want("analysts", "USE CATALOG"), want("engineers", "MODIFY"))},
			{
				// Another principal changes between plan and apply: the tag
				// no longer matches, ours is unchanged, so it is retried.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.EditBeforeNextIfMatch = func(o map[string]any) {
						o["privilege_assignments"] = append(o["privilege_assignments"].([]any),
							map[string]any{"principal": "auditors", "privileges": []any{"SELECT"}, "inherited_from": nil})
					}
					srv.Mu.Unlock()
				},
				Config: g(`"USE CATALOG", "SELECT"`),
				Check: resource.ComposeTestCheckFunc(
					want("analysts", "SELECT", "USE CATALOG"), want("auditors", "SELECT"))},
			{
				// Our own privileges change between plan and apply: drift, no retry.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.EditBeforeNextIfMatch = func(o map[string]any) {
						for _, a := range o["privilege_assignments"].([]any) {
							if am := a.(map[string]any); am["principal"] == "analysts" {
								am["privileges"] = []any{"MODIFY"}
							}
						}
					}
					srv.Mu.Unlock()
				},
				Config:      g(`"USE CATALOG"`),
				ExpectError: re("changed outside Terraform"),
			},
			{
				PreConfig: func() {
					if got := strings.Join(privsOf("analysts"), ","); got != "MODIFY" {
						t.Fatalf("the concurrent grant change was overwritten: analysts has %q", got)
					}
				},
				Config: ws("WS One"), Check: resource.ComposeTestCheckFunc(
					want("analysts"), want("engineers", "MODIFY"), want("auditors", "SELECT"))},
		},
	})
}

// Two grants on one securable share its ETag; both apply in one run.
// Privileges are spelled with spaces, as the service spells them; the
// underscore form is refused at plan time, and one that is not valid on the
// securable type is refused by the service.
func TestGrantPrivilegeNames(t *testing.T) {
	setup(t)
	onSchema := withSchema(false) + `
resource "cidp_grant" "s" {
  workspace      = cidp_workspace.ws.slug
  securable_type = "schema"
  full_name      = "${cidp_workspace.ws.home_catalog}.${cidp_schema.raw.name}"
  principal      = "analysts"
  privileges     = ["USE CATALOG"]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: ws("WS One") + fmt.Sprintf(grantBlock, `"USE_CATALOG"`), PlanOnly: true, ExpectError: re("value must be one of")},
			{Config: onSchema, ExpectError: re("USE CATALOG is not valid on a schema")},
		},
	})
}

func TestTwoGrantsOneSecurable(t *testing.T) {
	setup(t)
	two := ws("WS One") + fmt.Sprintf(grantBlock, `"USE CATALOG"`) +
		strings.NewReplacer(`"analysts" {`, `"engineers" {`, `principal      = "analysts"`, `principal      = "engineers"`).
			Replace(fmt.Sprintf(grantBlock, `"MODIFY"`))
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: two, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("cidp_grant.analysts", "privileges.#", "1"),
				resource.TestCheckResourceAttr("cidp_grant.engineers", "privileges.#", "1"),
			)},
			{Config: strings.ReplaceAll(two, `"USE CATALOG"`, `"SELECT"`)},
		},
	})
}

// Five grants on one securable, in parallel: create, update, destroy.
func TestManyGrantsOneSecurable(t *testing.T) {
	srv := setup(t)
	cfg := func(priv string) string {
		c := ws("WS One")
		for i := 0; i < 5; i++ {
			c += fmt.Sprintf(`
resource "cidp_grant" "g%d" {
  workspace      = cidp_workspace.ws.slug
  securable_type = "catalog"
  full_name      = cidp_workspace.ws.home_catalog
  principal      = "group-%d"
  privileges     = [%q]
}
`, i, i, priv)
		}
		return c
	}
	count := func(priv string, want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			n := 0
			for _, a := range srv.Get("/workspaces/ws1/permissions/catalog/ws1")["privilege_assignments"].([]any) {
				for _, v := range a.(map[string]any)["privileges"].([]any) {
					if v == priv {
						n++
					}
				}
			}
			if n != want {
				return fmt.Errorf("%d principals hold %s, want %d", n, priv, want)
			}
			return nil
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: cfg("USE CATALOG"), Check: count("USE CATALOG", 5)},
			{Config: cfg("SELECT"), Check: resource.ComposeTestCheckFunc(count("SELECT", 5), count("USE CATALOG", 0))},
			{Config: ws("WS One"), Check: count("SELECT", 0)},
		},
	})
}

const bindingConfig = `
resource "cidp_catalog" "shared" {
  name        = "shared"
  owner_group = "data-admins"
}

resource "cidp_catalog_binding" "b" {
  catalog   = cidp_catalog.shared.name
  workspace = cidp_workspace.ws.slug
  binding   = %q
}
`

func TestCatalogBinding(t *testing.T) {
	setup(t)
	b := func(mode string) string { return ws("WS One") + fmt.Sprintf(bindingConfig, mode) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: b("read_only"), Check: resource.TestCheckResourceAttr("cidp_catalog_binding.b", "id", "shared/ws1")},
			{Config: b("read_write"), Check: resource.TestCheckResourceAttr("cidp_catalog_binding.b", "binding", "read_write")},
			{ResourceName: "cidp_catalog_binding.b", ImportState: true, ImportStateId: "shared/ws1", ImportStateVerify: true},
		},
	})
}

const projectBlock = `
resource "cidp_project" "etl" {
  workspace   = cidp_workspace.ws.slug
  slug        = "etl"
  name        = "ETL"
  owner_group = "ws1-admins"
}
`

func TestProject(t *testing.T) {
	srv := setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: ws("WS One") + projectBlock, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("cidp_project.etl", "id", "ws1/etl"),
				resource.TestCheckResourceAttr("cidp_project.etl", "branch", "main"),
				resource.TestCheckResourceAttr("cidp_project.etl", "project_id", "prj-etl"),
			)},
			{Config: ws("WS One") + strings.Replace(projectBlock, `"ETL"`, `"Renamed"`, 1),
				ExpectError: re("cannot be changed in place")},
			{Config: ws("WS One") + strings.Replace(projectBlock, `slug        = "etl"`,
				`slug        = "etl"
  git_url     = "https://git.example.com/etl.git"`, 1),
				ExpectError: re("cannot be changed in place")},
			{Config: ws("WS One"), Check: objectGone(srv, "/workspaces/ws1/projects/etl")},
		},
	})
}

const jobConfig = `
provider "cidp" {}

resource "cidp_job" "nightly" {
  workspace = "ws1"
  project   = "etl"
  name      = %q
  enabled   = %t
}
`

func TestJob(t *testing.T) {
	srv := setup(t)
	jp := "/workspaces/ws1/projects/etl/jobs/nightly"
	srv.Put(jp, map[string]any{
		"name": "nightly", "description": nil, "run_as": "svc", "owner": "ws1-admins", "deployed": true,
		"enabled": true, "disabled_reason": nil, "schedule": "0 2 * * *", "timezone": "UTC",
		"triggers": []any{}, "tasks": 1, "commit_sha": "abc123", "target": nil,
	})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: fmt.Sprintf(jobConfig, "missing", true), ExpectError: re("Job not deployed")},
			{Config: fmt.Sprintf(jobConfig, "nightly", false), Check: resource.ComposeAggregateTestCheckFunc(
				objectField(srv, jp, "enabled", false),
				resource.TestCheckResourceAttr("cidp_job.nightly", "schedule", "0 2 * * *"),
			)},
			{Config: fmt.Sprintf(jobConfig, "nightly", true), Check: objectField(srv, jp, "enabled", true)},
		},
		// Destroy leaves the job where it is.
		CheckDestroy: objectField(srv, jp, "enabled", true),
	})
}

const dataConfig = `
resource "cidp_volume" "v" {
  workspace = cidp_schema.raw.workspace
  catalog   = cidp_schema.raw.catalog
  schema    = cidp_schema.raw.name
  name      = "landing"
}

resource "cidp_project" "p" {
  workspace = cidp_workspace.ws.slug
  slug      = "etl"
}

data "cidp_workspaces" "all" {
  depends_on = [cidp_schema.raw]
}

data "cidp_catalogs" "all" {
  depends_on = [cidp_workspace.ws]
}

data "cidp_catalog_bindings" "home" {
  catalog = cidp_workspace.ws.home_catalog
}

data "cidp_schemas" "home" {
  workspace  = cidp_schema.raw.workspace
  catalog    = cidp_schema.raw.catalog
  depends_on = [cidp_schema.raw]
}

data "cidp_volumes" "raw" {
  workspace  = cidp_volume.v.workspace
  catalog    = cidp_volume.v.catalog
  schema     = cidp_volume.v.schema
  depends_on = [cidp_volume.v]
}

data "cidp_projects" "all" {
  workspace  = cidp_project.p.workspace
  depends_on = [cidp_project.p]
}

data "cidp_jobs" "etl" {
  workspace  = cidp_project.p.workspace
  project    = cidp_project.p.slug
  depends_on = [cidp_project.p]
}
`

func TestDataSources(t *testing.T) {
	srv := setup(t)
	srv.Put("/workspaces/ws1/projects/etl/jobs/nightly", map[string]any{
		"name": "nightly", "description": nil, "run_as": "svc", "owner": "ws1-admins", "deployed": true,
		"enabled": false, "disabled_reason": "paused", "schedule": nil, "timezone": nil,
		"triggers": []any{}, "tasks": 1, "commit_sha": nil, "target": nil,
	})
	d := func(addr, k, v string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr("data."+addr, k, v)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: withSchema(false) + dataConfig,
			Check: resource.ComposeAggregateTestCheckFunc(
				d("cidp_workspaces.all", "workspaces.#", "1"),
				d("cidp_workspaces.all", "workspaces.0.slug", "ws1"),
				d("cidp_workspaces.all", "workspaces.0.viewer_groups.0", "analysts"),
				d("cidp_catalogs.all", "catalogs.0.name", "ws1"),
				d("cidp_catalog_bindings.home", "bindings.0.workspace", "ws1"),
				d("cidp_catalog_bindings.home", "bindings.0.binding", "read_write"),
				d("cidp_schemas.home", "schemas.#", "1"),
				d("cidp_schemas.home", "schemas.0.full_name", "ws1.raw"),
				d("cidp_volumes.raw", "volumes.0.full_name", "ws1.raw.landing"),
				d("cidp_projects.all", "projects.0.default_branch", "main"),
				d("cidp_jobs.etl", "jobs.0.name", "nightly"),
				d("cidp_jobs.etl", "jobs.0.enabled", "false"),
				d("cidp_jobs.etl", "jobs.0.disabled_reason", "paused"),
			),
		}},
	})
}

// unsetenv removes a variable for the test; the t.Setenv before it restores
// the original value afterwards.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

// TF4-1: the workspace's ETag is a hash of its JSON, which includes the
// viewers the service derives from grants. Destroying a viewer group's last
// grant first must not leave the workspace's DELETE failing with 412 (seen
// live on 17 Nov 2026): a tag change that does not touch the fields the
// resource manages is retried once with the fresh tag.
func TestTF4_1_WorkspaceDestroyAfterChildrenChangedItsTag(t *testing.T) {
	srv := setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: ws("WS One")},
			{
				PreConfig: func() { srv.Mu.Lock(); srv.FailNextIfMatch = true; srv.Mu.Unlock() },
				Config:    "provider \"cidp\" {}\n",
				Check:     objectGone(srv, "/workspaces/ws1"),
			},
		},
	})
}

// The service derives a workspace's viewers from the grants in its catalog
// (design G5). A viewer group whose last grant is revoked, as a destroyed
// cidp_grant does, disappears from viewer_groups. That must neither show as a
// change nor block a destroy (seen live on 17 Nov 2026).
func TestTF4_1_WorkspaceViewersFollowGrants(t *testing.T) {
	srv := setup(t)
	drop := func() { srv.Mutate("/workspaces/ws1", func(o map[string]any) { o["viewer_groups"] = []any{} }) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: ws("WS One")},
			{PreConfig: drop, Config: ws("WS One"), PlanOnly: true},
			{Config: "provider \"cidp\" {}\n", Check: objectGone(srv, "/workspaces/ws1")},
		},
	})
}
