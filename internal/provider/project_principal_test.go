package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/sovereign-data/terraform-provider-cidp/internal/fake"
)

// Project service principals (jobs 1.3; ETags from jobs 1.4).

const (
	principalPath = "/workspaces/ws1/projects/etl/principal"
	spJobPath     = "/workspaces/ws1/projects/etl/jobs/sync"
)

// seedPrincipalProject puts a workspace, a project and a deployed
// service-principal job held until the project has a principal.
func seedPrincipalProject(srv *fake.Server) {
	srv.Put("/workspaces/ws1", map[string]any{"slug": "ws1", "viewer_groups": []any{"analysts"}, "admin_group": "ws1-admins"})
	srv.Put("/workspaces/ws1/projects/etl", map[string]any{"slug": "etl", "owner_group": "etl-owners", "grantees": []any{"etl-runners"}})
	srv.Put(spJobPath, map[string]any{
		"name": "sync", "description": nil, "run_as": "service_principal", "owner": "etl-owners", "deployed": true,
		"enabled": false, "disabled_reason": fake.NeedsPrincipal, "schedule": nil, "timezone": "UTC",
		"triggers": []any{}, "tasks": 1, "commit_sha": "abc123", "target": nil,
	})
}

func principalConfig(groups string, withJob bool) string {
	c := fmt.Sprintf(`
provider "cidp" {}

resource "cidp_project_principal" "etl" {
  workspace = "ws1"
  project   = "etl"
  groups    = %s
}
`, groups)
	if withJob {
		c += `
resource "cidp_job" "sync" {
  workspace  = "ws1"
  project    = "etl"
  name       = "sync"
  enabled    = true
  depends_on = [cidp_project_principal.etl]
}
`
	}
	return c
}

func principalCreates(srv *fake.Server, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		srv.Mu.Lock()
		defer srv.Mu.Unlock()
		if n := srv.Creates[principalPath]; n != want {
			return fmt.Errorf("%d principals created, want %d", n, want)
		}
		return nil
	}
}

func TestProjectPrincipal(t *testing.T) {
	srv := setup(t)
	seedPrincipalProject(srv)
	two := `["etl-owners", "analysts"]`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			// A group that is not the workspace's or the project's is refused.
			{Config: principalConfig(`["someone-else"]`, false), ExpectError: re("Not a group of this workspace or project: someone-else")},
			{
				// Creating the principal releases the held job; cidp_job then
				// finds it enabled and has nothing to send.
				Config: principalConfig(two, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cidp_project_principal.etl", "id", "ws1/etl"),
					resource.TestCheckResourceAttr("cidp_project_principal.etl", "client_id", "portal-data-sp-ws1-etl"),
					resource.TestCheckResourceAttr("cidp_project_principal.etl", "username", "service-account-portal-data-sp-ws1-etl"),
					resource.TestCheckResourceAttr("cidp_project_principal.etl", "created_by", fake.ClientID),
					resource.TestCheckResourceAttrSet("cidp_project_principal.etl", "created_at"),
					resource.TestCheckTypeSetElemAttr("cidp_project_principal.etl", "groups.*", "analysts"),
					objectField(srv, principalPath, "groups", []any{"analysts", "etl-owners"}),
					objectField(srv, spJobPath, "enabled", true),
					resource.TestCheckNoResourceAttr("cidp_job.sync", "disabled_reason"),
					principalCreates(srv, 1),
				),
			},
			{Config: principalConfig(two, true), PlanOnly: true},
			// A run moves last_used_at (and the ETag); that is not drift.
			{
				PreConfig: func() { srv.UsePrincipal("ws1", "etl", "2026-11-17T00:00:00Z") },
				Config:    principalConfig(two, true),
				PlanOnly:  true,
			},
			// The groups are fixed at create.
			{Config: principalConfig(`["analysts"]`, true), ExpectError: re("cannot be changed in place")},
			{
				// Deleted outside Terraform: the plan creates it again.
				PreConfig: func() {
					srv.Mu.Lock()
					delete(srv.Objects, principalPath)
					srv.Mu.Unlock()
				},
				Config:             principalConfig(two, true),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: principalConfig(two, true), Check: principalCreates(srv, 2)},
			{
				// The delete carries the tag of the last read; a run in between
				// moves it. The groups are unchanged, so the delete is retried
				// with the fresh tag. The service then holds the job again.
				PreConfig: func() {
					srv.EditBeforeNextIfMatch = func(o map[string]any) { o["last_used_at"] = "2026-11-18T00:00:00Z" }
				},
				Config: "provider \"cidp\" {}\n",
				Check: resource.ComposeAggregateTestCheckFunc(
					objectGone(srv, principalPath),
					objectField(srv, spJobPath, "enabled", false),
					objectField(srv, spJobPath, "disabled_reason", fake.NeedsPrincipal),
				),
			},
		},
	})
}

// A principal made outside Terraform (or by a create whose answer was lost)
// is reported, not adopted. A principal whose groups changed after the last
// read is not deleted: the 412 stands and the user re-plans.
func TestProjectPrincipalConflicts(t *testing.T) {
	srv := setup(t)
	seedPrincipalProject(srv)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					srv.Put(principalPath, map[string]any{"client_id": "portal-data-sp-ws1-etl", "groups": []any{"analysts"},
						"created_by": "alice", "created_at": "2026-11-01T00:00:00Z"})
				},
				Config:      principalConfig(`["analysts"]`, false),
				ExpectError: re("Project already has a service principal"),
			},
			{
				// No group holds CAN RUN: the service's 409 is shown as is.
				PreConfig: func() {
					srv.Mu.Lock()
					delete(srv.Objects, principalPath)
					srv.CanRunGroups = []string{"etl-runners"}
					srv.Mu.Unlock()
				},
				Config:      principalConfig(`["analysts", "etl-owners"]`, false),
				ExpectError: re("could not run this project's jobs"),
			},
			{
				// A grantee of the project may be a group of the principal.
				Config: principalConfig(`["analysts", "etl-runners"]`, false),
				Check:  objectField(srv, principalPath, "groups", []any{"analysts", "etl-runners"}),
			},
			{
				PreConfig: func() {
					srv.EditBeforeNextIfMatch = func(o map[string]any) { o["groups"] = []any{"etl-runners"} }
				},
				Config:      "provider \"cidp\" {}\n",
				ExpectError: re("changed outside Terraform"),
			},
			{Config: "provider \"cidp\" {}\n", Check: objectGone(srv, principalPath)},
		},
	})
}

// A create whose answer is lost is not retried (it has no Idempotency-Key):
// the apply fails, and the next one reports the principal it made.
func TestProjectPrincipalLostAnswer(t *testing.T) {
	srv := setup(t)
	seedPrincipalProject(srv)
	cfg := principalConfig(`["analysts"]`, false)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{PreConfig: func() { srv.FailAfterCommitOnce = true }, Config: cfg, ExpectError: re("503")},
			{Config: cfg, ExpectError: re("Project already has a service principal")},
			{
				PreConfig: func() {
					srv.Mu.Lock()
					delete(srv.Objects, principalPath)
					srv.Mu.Unlock()
				},
				Config: cfg,
				Check:  principalCreates(srv, 2), // one lost, none retried, this one

			},
		},
	})
}

// Without a principal, the service refuses to enable a service-principal job:
// cidp_job shows the refusal as is.
func TestJobNeedsPrincipal(t *testing.T) {
	srv := setup(t)
	seedPrincipalProject(srv)
	job := `
provider "cidp" {}

resource "cidp_job" "sync" {
  workspace = "ws1"
  project   = "etl"
  name      = "sync"
  enabled   = true
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: job, ExpectError: re("sync runs as the project's service principal, which does not exist")},
			{
				Config: principalConfig(`["analysts"]`, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					objectField(srv, spJobPath, "enabled", true),
					objectField(srv, spJobPath, "disabled_reason", nil),
				),
			},
		},
	})
}
