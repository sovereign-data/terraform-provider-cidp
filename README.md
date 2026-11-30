# terraform-provider-cidp

Terraform provider for the data service of CIDP (Cloud Independent Data Platform), built on the stable operations
of its data API v1 (`/api/data/v1`). It implements the OpenSpec change
`data-terraform-provider` in the `ai-portal-data` repository
(`openspec/changes/data-terraform-provider/`).

> **Status: built on request, not released.** The spec says to build this only
> on customer request. Before release, record the dependency exception below
> (scenario TF0-1).

## Licence check (TF0-1): fails as specified

TF0-1 allows only MIT- or Apache-2.0-licensed dependencies. A Terraform provider
cannot meet that:

| Dependency | Licence |
|---|---|
| `hashicorp/terraform-plugin-framework`, `-framework-validators`, `-go`, `-log`, `-testing`, `-docs` | MPL-2.0 |
| Terraform CLI (needed to run the provider and the tests) | BUSL-1.1 |

Every Terraform provider links the MPL-2.0 plugin libraries, so the spec's
licence rule has to change, or this repository needs a recorded exception.
MPL-2.0 is file-level copyleft: it does not affect the licence of this
repository's own code.

## Licence

This repository's own code is licensed under the [Apache License 2.0](LICENSE)
(owner's decision, 2026-11-16, "for now"). The dependency exception above is a
separate question and still open.

## What it manages

| Resource | API | Changes in place | Fixed at create (changing fails the plan) | Replaces on change |
|---|---|---|---|---|
| `cidp_workspace` | `/workspaces` | `default_catalog` | `display_name`, `viewer_groups`, `admin_group`, `external_id` | `slug` |
| `cidp_catalog` ¹ | `/catalogs` | `comment`, `isolation` | `owner_group`, `storage_location` | `name` |
| `cidp_catalog_binding` | `/catalogs/{c}/bindings/{ws}` | `binding` | – | `catalog`, `workspace` |
| `cidp_schema` | `…/catalogs/{c}/schemas` | `force_destroy` | – | all other inputs |
| `cidp_storage_location` ³ | `/storage-locations` | `comment` | `url` | `name` |
| `cidp_storage_location_grant` ³ | `/storage-locations/{l}/permissions` | `privileges` | – | `storage_location`, `group` |
| `cidp_volume` | `…/schemas/{s}/volumes` | `force_destroy` | `comment`, `owner_group`, `volume_type`, `storage_location`, `storage_path` | `workspace`, `catalog`, `schema`, `name` |
| `cidp_grant` | `…/permissions/{type}/{name}` | `privileges` | – | `workspace`, `securable_type`, `full_name`, `principal` |
| `cidp_project` | `…/projects` | – | `name`, `description`, `owner_group`, `git_url`, `branch`, `template` | `workspace`, `slug` |
| `cidp_project_principal` ⁴ | `…/projects/{p}/principal` | – | `groups` | `workspace`, `project` |
| `cidp_job` ² | `…/projects/{p}/jobs/{name}` | `enabled` | – | `workspace`, `project`, `name` |

¹ Not in the spec's list (TF-2). It is added because a binding needs a shared catalog to bind.
² Jobs are deployed from a project's job definitions; the API cannot create or delete
them. The resource takes over a deployed job and sets `enabled`. Destroy only drops it
from state, with a warning.
³ Not in the spec's list (TF-2) either. Catalogs, schemas and external volumes refer to a
storage location by name, and a workspace administrator needs a grant on it to create an
external volume (catalog service 1.13 and 1.14).
⁴ Not in the spec's list (TF-2) either. A project's `run_as: service_principal` jobs
are held until it has one; destroying it holds them again. The client secret stays in
the service and never reaches state.

Data sources: `cidp_workspaces`, `cidp_catalogs`,
`cidp_catalog_bindings`, `cidp_storage_locations`, `cidp_schemas`, `cidp_volumes`,
`cidp_projects`, `cidp_jobs`. Each follows the list cursor to the end.

Generated docs are in [`docs/`](docs/) (registry layout, built from [`templates/`](templates/) and the schema descriptions), and examples in [`examples/`](examples/). Start with the [getting-started guide](docs/guides/getting-started.md).

### Why some fields fail the plan instead of replacing

The v1 API has no update for these fields. For a workspace or project, the usual
Terraform answer (`RequiresReplace`) means deleting it and everything in it. So a
change to such a field fails `terraform plan` with an error that explains why.
To really recreate the object, change its identity (`slug`, or `name` for a
catalog) or run `terraform taint <address>` and apply
(`-replace` does not get past the plan check).

## Authentication (TF-3)

Sign-in is service-principal only, with the OAuth2 client-credentials grant.

| Setting | Attribute | Environment |
|---|---|---|
| Platform URL (no path) | `host` | `CIDP_HOST` |
| Client id | `client_id` | `CIDP_CLIENT_ID` |
| Client secret | – (environment only) | `CIDP_CLIENT_SECRET` |
| Extra CA bundle | `ca_cert_file` | `CIDP_CA_CERT_FILE` |
| Skip TLS verification (development only) | `insecure` | `CIDP_INSECURE` |
| Request timeout in seconds | `timeout_seconds` | `CIDP_TIMEOUT` |

- There is no username, password or token attribute.
- The provider fails when `CIDP_USERNAME` or `CIDP_PASSWORD` is set, and it
  refuses the data service's own client (`portal-data-svc`).
- It finds the token endpoint through OIDC discovery on the issuer that
  `GET /api/data/v1/config` reports.
- It refuses plain `http://` to any host other than loopback.

## How it behaves

- **Version check (TF-1).** At configure time the provider reads
  `/config.service_versions` and refuses a service older than it needs, naming
  each version that is too old (`internal/client/versions.go`).
- **Concurrency (TF-4).**
  - Every resource keeps the ETag from its last read in private state and sends
    it as `If-Match` on update and delete.
  - A `412` fails the apply with "changed outside Terraform … run `terraform
    plan` again". The provider never overwrites the change.
  - Exceptions: the ETag of a catalog also covers its bindings, and a
    permissions document (also a storage location's grant set) covers every
    principal, and a project principal's tag moves with every run
    (`last_used_at`). So when the tag no longer
    matches but the fields this resource owns are unchanged, the provider retries
    once with the fresh tag. If those fields did change, the 412 stands.
  - Grants on the same securable are applied one at a time within one provider
    process. Grants applied by aliased providers or by separate runs rely on
    that single retry.
  - Bindings have no single GET, so they are written without `If-Match`.
    Storage locations have no ETag in the contract, so `comment` changes and
    deletes are sent without `If-Match` too.
- **Idempotent creates (TF-4).** Creates of workspaces, catalogs, schemas,
  storage locations and projects send an `Idempotency-Key`, and a retry reuses the same key, so a lost
  response creates one object, not two. Volume create has no key in the
  contract, so it is never retried. Nor is the project principal create (a `PUT`
  without a key): a lost answer is reported on the next apply as a principal that
  already exists.
- **Refusals (TF-5).** A service refusal fails the apply and is shown as is.
  - `force_destroy` on a schema sends `confirm`, which drops its tables.
  - The volume API always deletes a managed volume's files with it, so the guard
    for volumes runs in the provider: without `force_destroy`, destroying a
    managed volume that holds files fails. An external volume's files stay in
    its storage location, so it is destroyed without the guard.
- **Retries.** The provider retries `GET`, `PUT` (except the project principal
  create), `DELETE` and keyed `POST` on
  429, 502, 503 and 504, and also on 500 for `GET`. It backs off from 500 ms to
  30 s, honours `Retry-After`, and refreshes the token once on a 401.

## Not covered

Deployments, service accounts other than the project principal, secrets, table
DDL, and every preview (non-stable) operation.

## Development

```sh
make build       # ./terraform-provider-cidp
make test        # client tests + terraform plan/apply tests against the fake
make check       # fmt, vet, golangci-lint, tests
make docs        # regenerate docs/ (tfplugindocs)
make install     # local filesystem mirror, version 0.1.0
```

- The tests run real `terraform` plans and applies (`resource.UnitTest`) against
  `internal/fake`, an in-process fake of the data service. They need `terraform`
  on `PATH` and need neither network access nor a live service.
- **They have not been run against a live data service.**
- Each spec scenario has a test: TF2-1, TF3-1, TF4-1 (drift, a stale plan, and
  create-once on retry), and TF5-1 (`internal/provider/provider_test.go`).
