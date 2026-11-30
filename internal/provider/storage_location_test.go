package provider

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/sovereign-data/terraform-provider-cidp/internal/fake"
)

// Storage locations, their grants and external volumes (catalog 1.13, 1.14).

func locationBlock(name, url, comment string) string {
	c := ""
	if comment != "" {
		c = fmt.Sprintf("\n  comment = %q", comment)
	}
	return fmt.Sprintf(`
resource "cidp_storage_location" "%s" {
  name = %q
  url  = %q%s
}
`, name, name, url, c)
}

func locationField(srv *fake.Server, name, k string, want any) resource.TestCheckFunc {
	return objectField(srv, "/storage-locations/"+name, k, want)
}

func TestStorageLocation(t *testing.T) {
	srv := setup(t)
	srv.FailAfterCommitOnce = true // the first keyed create loses its response
	three := func(comment string) string {
		return "provider \"cidp\" {}\n" + locationBlock("landing", "s3://lake/landing", comment) +
			locationBlock("archive", "s3://lake/archive", "") + locationBlock("raw", "s3://raw-bucket", "")
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				// Three locations: reading them back pages through the list.
				Config: three("files from producers"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cidp_storage_location.landing", "id", "landing"),
					resource.TestCheckResourceAttr("cidp_storage_location.raw", "url", "s3://raw-bucket"),
					locationField(srv, "landing", "comment", "files from producers"),
					func(*terraform.State) error {
						if n := srv.Creates["/storage-locations"]; n != 3 {
							return fmt.Errorf("%d locations created, want 3 (a retried keyed create made two)", n)
						}
						return nil
					},
				),
			},
			{Config: three("files from producers"), PlanOnly: true},
			// comment changes in place, and removing it clears it.
			{Config: three("renamed"), Check: locationField(srv, "landing", "comment", "renamed")},
			{Config: three(""), Check: locationField(srv, "landing", "comment", nil)},
			{
				// An edit in the portal shows as drift.
				PreConfig:          func() { srv.Mutate("/storage-locations/landing", func(o map[string]any) { o["comment"] = "edited" }) },
				Config:             three(""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: three(""), Check: locationField(srv, "landing", "comment", nil)},
			// The URL is fixed at create: a change fails the plan.
			{Config: strings.Replace(three(""), "s3://lake/landing", "s3://lake/landing2", 1), ExpectError: re("cannot be changed in place")},
			// The service's patterns are checked at plan time.
			{Config: strings.Replace(three(""), "s3://lake/landing", "s3://lake/landing/", 1), ExpectError: re("without a trailing")},
			{Config: strings.Replace(three(""), `name = "raw"`, `name = "Raw"`, 1), ExpectError: re("lowercase letters")},
			{
				Config: three("") + `
data "cidp_storage_locations" "all" {}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.cidp_storage_locations.all", "storage_locations.#", "3"),
					resource.TestCheckResourceAttr("data.cidp_storage_locations.all", "storage_locations.0.name", "archive"),
					resource.TestCheckResourceAttr("data.cidp_storage_locations.all", "storage_locations.0.catalogs", "0"),
				),
			},
			{Config: `provider "cidp" {}`, Check: objectGone(srv, "/storage-locations/landing")},
		},
	})
}

// A location with a catalog under it is not deleted (409 location_in_use).
func TestStorageLocationInUse(t *testing.T) {
	srv := setup(t)
	loc := "provider \"cidp\" {}\n" + locationBlock("landing", "s3://lake/landing", "")
	catalog := `
resource "cidp_catalog" "shared" {
  name             = "shared"
  owner_group      = "data-admins"
  storage_location = "landing"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: loc},
			{Config: loc + catalog},
			{Config: `provider "cidp" {}` + catalog, ExpectError: re("location_in_use")},
			{
				PreConfig: func() {
					if srv.Get("/storage-locations/landing") == nil {
						t.Fatal("the location was deleted with a catalog under it")
					}
				},
				Config: loc + catalog,
			},
			{Config: loc, Check: objectGone(srv, "/catalogs/shared")},
		},
	})
}

func locationGrantBlock(name, location, group string) string {
	return fmt.Sprintf(`
resource "cidp_storage_location_grant" "%s" {
  storage_location = %s
  group            = %q
  privileges       = ["CREATE EXTERNAL VOLUME"]
}
`, name, location, group)
}

func grantsAre(srv *fake.Server, location string, groups ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var got []string
		for g, privs := range srv.LocationGrants(location) {
			if !slices.Equal(privs, []string{fake.CreateExternalVolume}) {
				return fmt.Errorf("%s holds %v", g, privs)
			}
			got = append(got, g)
		}
		slices.Sort(got)
		slices.Sort(groups)
		if !slices.Equal(got, groups) {
			return fmt.Errorf("groups with grants on %s: %v, want %v", location, got, groups)
		}
		return nil
	}
}

func TestStorageLocationGrant(t *testing.T) {
	srv := setup(t)
	loc := "provider \"cidp\" {}\n" + locationBlock("landing", "s3://lake/landing", "")
	ref := "cidp_storage_location.landing.name"
	one := loc + locationGrantBlock("ingest", ref, "ingest-admins")
	two := one + locationGrantBlock("finance", ref, "finance-admins")
	addOutsider := func(o map[string]any) {
		o["grants"] = append(o["grants"].([]any), map[string]any{"group": "portal-admins",
			"privilege": fake.CreateExternalVolume, "granted_by": "someone", "granted_at": "2026-11-30T00:00:00Z"})
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: one,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cidp_storage_location_grant.ingest", "id", "landing/ingest-admins"),
					grantsAre(srv, "landing", "ingest-admins"),
				),
			},
			{
				// A grant made in the portal for another group is kept when
				// this one writes the whole set back.
				PreConfig: func() {
					srv.SetLocationGrants("landing", map[string][]string{
						"ingest-admins": {fake.CreateExternalVolume}, "portal-admins": {fake.CreateExternalVolume}})
				},
				Config: two,
				Check:  grantsAre(srv, "landing", "ingest-admins", "finance-admins", "portal-admins"),
			},
			{
				// Revoked in the portal: planned again.
				PreConfig: func() {
					srv.SetLocationGrants("landing", map[string][]string{
						"ingest-admins": {fake.CreateExternalVolume}, "portal-admins": {fake.CreateExternalVolume}})
				},
				Config:             two,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: two, Check: grantsAre(srv, "landing", "ingest-admins", "finance-admins", "portal-admins")},
			{
				// Another group's grant lands between plan and apply: the tag
				// is stale, but this group's grant is not, so the revoke is
				// retried and the other grant is kept.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.EditBeforeNextIfMatch = func(o map[string]any) {
						o["grants"] = append(o["grants"].([]any), map[string]any{"group": "late-admins",
							"privilege": fake.CreateExternalVolume, "granted_by": "someone", "granted_at": "2026-11-30T00:00:00Z"})
					}
					srv.Mu.Unlock()
				},
				Config: one,
				Check:  grantsAre(srv, "landing", "ingest-admins", "portal-admins", "late-admins"),
			},
			{
				// This group's own grant changes between plan and apply: the
				// 412 stands and the plan is reported stale.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.EditBeforeNextIfMatch = func(o map[string]any) {
						var kept []any
						for _, g := range o["grants"].([]any) {
							if g.(map[string]any)["group"] != "ingest-admins" {
								kept = append(kept, g)
							}
						}
						o["grants"] = kept
						addOutsider(o)
					}
					srv.Mu.Unlock()
				},
				Config:      loc,
				ExpectError: re("changed outside Terraform"),
			},
			// The location goes, and its grants with it.
			{Config: `provider "cidp" {}`, Check: objectGone(srv, "/storage-locations/landing/permissions")},
			{Config: one + `
resource "cidp_storage_location_grant" "bad" {
  storage_location = "landing"
  group            = "x"
  privileges       = ["SELECT"]
}
`, PlanOnly: true, ExpectError: re("CREATE EXTERNAL VOLUME")},
		},
	})
}

// Grants applied in parallel on one location do not lose each other's
// writes, although each PUT replaces the whole set.
func TestManyGrantsOneLocation(t *testing.T) {
	srv := setup(t)
	cfg := func(n int) string {
		c := "provider \"cidp\" {}\n" + locationBlock("landing", "s3://lake/landing", "")
		for i := 0; i < n; i++ {
			c += locationGrantBlock(fmt.Sprintf("g%d", i), "cidp_storage_location.landing.name", fmt.Sprintf("group-%d", i))
		}
		return c
	}
	var five []string
	for i := 0; i < 5; i++ {
		five = append(five, fmt.Sprintf("group-%d", i))
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: cfg(5), Check: grantsAre(srv, "landing", five...)},
			{Config: cfg(2), Check: grantsAre(srv, "landing", "group-0", "group-1")},
			{Config: cfg(0), Check: grantsAre(srv, "landing")},
		},
	})
}

const externalVolumeBlock = `
resource "cidp_volume" "orders" {
  workspace        = cidp_workspace.ws.slug
  catalog          = cidp_workspace.ws.home_catalog
  schema           = cidp_schema.raw.name
  name             = "orders"
  volume_type      = "EXTERNAL"
  storage_location = cidp_storage_location.landing.name
  storage_path     = %q
}
`

func withExternalVolume(storagePath string) string {
	return withSchema(false) + locationBlock("landing", "s3://lake/landing", "") + fmt.Sprintf(externalVolumeBlock, storagePath)
}

func TestExternalVolume(t *testing.T) {
	srv := setup(t)
	vp := schemaPath + "/volumes/orders"
	base := withSchema(false) + locationBlock("landing", "s3://lake/landing", "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: withExternalVolume("orders/eu"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cidp_volume.orders", "volume_type", "EXTERNAL"),
					resource.TestCheckResourceAttr("cidp_volume.orders", "storage_location", "landing"),
					resource.TestCheckResourceAttr("cidp_volume.orders", "storage_path", "orders/eu"),
					objectField(srv, vp, "storage_path", "orders/eu"),
				),
			},
			{Config: withExternalVolume("orders/eu"), PlanOnly: true},
			// The path and type are fixed at create.
			{Config: withExternalVolume("orders/us"), ExpectError: re("cannot be changed in place")},
			{
				Config:      strings.Replace(withExternalVolume("orders/eu"), `"EXTERNAL"`, `"MANAGED"`, 1),
				ExpectError: re("is for an EXTERNAL volume"),
			},
			{
				// The location holds an external volume: it is not deleted.
				Config:      withSchema(false) + strings.Replace(fmt.Sprintf(externalVolumeBlock, "orders/eu"), "cidp_storage_location.landing.name", `"landing"`, 1),
				ExpectError: re("location_in_use"),
			},
			{
				// The files are the producer's: the volume is destroyed without
				// force_destroy, its files are not listed, and they stay.
				PreConfig: func() {
					srv.Mu.Lock()
					srv.VolumeFiles[vp] = 3
					srv.Requests = nil
					srv.Mu.Unlock()
				},
				Config: base,
				Check: resource.ComposeAggregateTestCheckFunc(
					objectGone(srv, vp),
					func(*terraform.State) error {
						srv.Mu.Lock()
						defer srv.Mu.Unlock()
						if srv.VolumeFiles[vp] != 3 {
							return fmt.Errorf("the external volume's files were deleted")
						}
						for _, r := range srv.Requests {
							if strings.HasSuffix(r, "/volumes/orders/files") {
								return fmt.Errorf("the files of an external volume were listed: %s", r)
							}
						}
						return nil
					},
				),
			},
		},
	})
}

func TestExternalVolumeConfig(t *testing.T) {
	setup(t)
	missing := withSchema(false) + locationBlock("landing", "s3://lake/landing", "") + `
resource "cidp_volume" "orders" {
  workspace   = cidp_workspace.ws.slug
  catalog     = cidp_workspace.ws.home_catalog
  schema      = cidp_schema.raw.name
  name        = "orders"
  volume_type = "EXTERNAL"
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: missing, PlanOnly: true, ExpectError: re("Missing storage_path")},
			{Config: withExternalVolume("/orders/"), PlanOnly: true, ExpectError: re("without a leading or trailing")},
			{Config: withExternalVolume("orders/../x"), ExpectError: re("storage_path")},
		},
	})
}

// FA8: a principal without data.admin may create an external volume only when
// one of its groups holds CREATE EXTERNAL VOLUME on the storage location.
func TestExternalVolumeNeedsGrant(t *testing.T) {
	srv := setup(t)
	callerGroups := func(g []string) func() {
		return func() {
			srv.Mu.Lock()
			defer srv.Mu.Unlock()
			srv.CallerGroups = g
		}
	}
	base := withSchema(false) + locationBlock("landing", "s3://lake/landing", "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: base},
			{
				PreConfig:   callerGroups([]string{"SG-Eng"}),
				Config:      withExternalVolume("orders/eu"),
				ExpectError: re("needs data.admin, or CREATE EXTERNAL VOLUME"),
			},
			{
				PreConfig: func() {
					srv.SetLocationGrants("landing", map[string][]string{"SG-Eng": {fake.CreateExternalVolume}})
				},
				Config: withExternalVolume("orders/eu"),
				Check:  objectField(srv, schemaPath+"/volumes/orders", "volume_type", "EXTERNAL"),
			},
			{PreConfig: callerGroups(nil), Config: withExternalVolume("orders/eu"), PlanOnly: true},
		},
	})
}
