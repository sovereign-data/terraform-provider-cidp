# Architecture

```
 Terraform CLI (operator / CI)
        │  gRPC (plugin protocol 6, local process)
        ▼
 terraform-provider-cidp ── HTTPS ──▶ CIDP data service  {host}/api/data/v1
        │                                        │ GET /config (no auth): service_versions, oidc issuer
        │  HTTPS: OIDC discovery + token         ▼
        └──────────────────────────────▶ OIDC issuer reported by /config (client-credentials grant)
```

- **Where it runs:** inside the caller's Terraform process. It has no listener, and keeps no state
  beyond Terraform state and its private state (the ETags).
- **Startup:** `GET /config` without a token. The provider checks `service_versions` against
  `client.MinServiceVersions` (TF-1). It then runs OIDC discovery on the reported issuer and checks
  that the token endpoint uses https (loopback excepted).
- **Auth:** OAuth2 client credentials only. The token is cached in memory, renewed 30 s before it
  expires, and renewed once more on a 401.
- **Requests:**
  - Each request carries `X-Request-Id`. Errors show the service's `request_id`.
  - Redirects are not followed, so a bearer token never goes to another host.
- **Writes:**
  - Every update and delete carries `If-Match` with the ETag from the last read. Bindings are the
    exception: they have no single GET.
  - Keyed creates carry an `Idempotency-Key`: random per create, and reused on every retry of that
    create.

## Where this differs from the Chameleon provider

| | Chameleon (`data-platform-terraform-provider`) | cidp |
|---|---|---|
| Backend | Chameleon BFF, `/api/platform/v1`, `X-Workspace` header | Data service v1, workspace in the path |
| Auth | static token, client credentials or ROPC | client credentials only; ROPC and password env vars are refused |
| Token endpoint | configured (`oidc_endpoint`, realm) | discovered from `/config` |
| Plain http | warning | refused unless loopback |
| Version check | none | refuses an older service (TF-1) |
| Concurrency | last write wins | ETag/If-Match on every write; a 412 asks for a re-plan |
| Create retries | none | Idempotency-Key, so a retry never duplicates |
| Fields the API cannot update | `RequiresReplace` | the plan fails (`immutable`); replace only on identity |
| Data loss on destroy | service decides | `force_destroy`, otherwise the service's (or provider's) refusal stands |
| Surface | ~20 resources (warehouses, contracts, ontology, …) | 8 resources and 7 list data sources from the stable v1 operations |
| Tests | acceptance tests against a live BFF | `resource.UnitTest` against an in-process fake; no live tests yet |

## Idempotency key: deviation from the design

The design says the Idempotency-Key is derived "from the resource address". The provider instead
uses a random key per create call and reuses it across that call's retries. The reason: the
service replays a key for 24 hours. A key derived from the address would replay the old response
after a destroy and re-create within that window, so Terraform would get back an object that is
gone. A random key per call still gives what the scenario asks for: a retried create makes one
object.
