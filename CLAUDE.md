# terraform-provider-cidp: working conventions

## Source of truth

- **API contract:** `../cidp-sdk/contract/openapi-v1.json`. Use only operations marked stable.
- **Spec:** `../ai-portal-data/openspec/changes/data-terraform-provider/`. Each spec scenario has a test in
  `internal/provider/provider_test.go`. Keep it that way.
- Don't edit `ai-portal-data` or `cidp-sdk` from here.

## Layout

- `internal/client`: the HTTP client. It handles auth, the version check, retries, ETag/If-Match and
  Idempotency-Key. It has no Terraform imports.
- `internal/fake`: an in-process fake of the data service, used by both test packages. When the
  provider starts relying on a new service behaviour, add that behaviour here first.
- `internal/provider`: the resources (`resource_*.go`), the list data sources (`data_sources.go`) and
  the shared helpers (`common.go`).

## Rules

- **Auth:** client credentials only. Never add a username, password or token attribute.
  The secret comes from `CIDP_CLIENT_SECRET` only.
- **ETags:** keep the ETag from the last read in private state (`getETag`/`setETag`) and send it as
  If-Match on every update and delete.
  - Report a 412 through `addAPIError`, which tells the user to re-plan.
  - Retry with a fresh tag only when the tag covers more than the resource owns (catalog bindings,
    other principals' grants) and the fields the resource owns are unchanged.
- **Create-only fields:** use the `immutable` plan modifier, so a change fails the plan. Use
  `RequiresReplace` only for identity attributes, or where replacing loses nothing.
- **Destroy:** never send a destructive `confirm` unless `force_destroy` is set. The exceptions are
  volume and project deletes, whose API requires `confirm`. For volumes the guard therefore runs
  in the provider.
- **Creates:** a create without an Idempotency-Key in the contract must not be retried. The client
  enforces this (`Request.Keyed`).

## Examples: create, don't import

- The platform is provisioned by creating resources and wiring them together with references.
- Per-resource examples are `resource.tf` only. Don't add `import.sh`, `import {}` blocks or
  `terraform import` snippets.
- `ImportState` stays as an undocumented capability. After `make docs`, `docs/resources/*` must
  have no Import sections.
- Docs pages come from `templates/` (tfplugindocs). Each resource template has a hand-written
  Lifecycle table (in place / fixed at create / replaces) and Destroy note: update it when a plan
  modifier or delete behaviour changes. `TestEveryAttributeIsDescribed` fails on an undescribed attribute.

## Before you finish

Run `make check`. It runs fmt, vet, golangci-lint and the tests, and needs `terraform` on PATH.
golangci-lint must be built with Go >= the go.mod version.
