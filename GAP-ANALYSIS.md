# Gap analysis: configuring and deploying CIDP end to end

Date: 2026-11-16. Sources:
- the v1 contract (`../cidp-sdk/contract/openapi-v1.json`, 187 operations);
- `../ai-portal-data` (quickstart, `platform/`, the service routers, openspec);
- `../ai-portal` (GitOps);
- the data-platform-map scope docs;
- the old Chameleon provider.

**Question:** what does it take to stand up a working CIDP tenant, from nothing, and how much of that can be declared and repeated? Where does this provider fit, and what is missing?

## 1. Summary

A CIDP tenant is built in five layers. This provider covers **layer 3** (data contents) almost fully for the stable API, covers half of **layer 4** (projects and jobs), and nothing below that. The biggest gaps are not in the provider:

| # | Layer | How it is done today | Declarative? | Gap |
|---|---|---|---|---|
| 0 | Infrastructure: Postgres, Keycloak, Ranger, Polaris, SQE, object store, Kafka, data service | Docker Compose (dev only, complete); Helm chart and operator for the **data service only**; Strimzi manifests for Kafka | Partly | **No production deployment for Polaris, Ranger, SQE, Keycloak or the object store found in `ai-portal-data` or `ai-portal`.** The only charts there are data, spark-gateway, portal and wiki. The SBP tenant does not install the data app. |
| 1 | Identity: realm, clients, groups | Realm JSON import (`realm-portal.json`) and `bootstrap.py phase_keycloak` | Partly (JSON) | No client for Terraform. Groups are mapped, never created. Nothing manages groups per tenant. |
| 2 | Platform config: Polaris realm, Ranger service-defs, storage locations, engines, git hosts, limits | `bootstrap.py`, env vars, API (storage locations) | No | Bootstrap is a script; **storage locations are stable API but not in the provider.** |
| 3 | Data contents: workspaces, catalogs, bindings, schemas, volumes, grants | API, UI, CLI (read and grants), dev seed | **Yes: this provider** | Tables, and permissions on volumes. |
| 4 | Workloads: projects, job deployment, job principal, job/project permissions | API, CLI `cidp jobs deploy`, `project.yml` / `databricks.yml` in git | Half | **Deployment and the job principal are stable API but not in the provider.** A job with `run_as: service_principal` is held (`needs_principal`) until its project has one. |

**The three highest-value additions to the provider are:**
1. `cidp_storage_location`;
2. `cidp_project_principal`;
3. `cidp_project_deployment`.

All three are stable. Together they let one `terraform apply` take a tenant from an empty platform to running jobs. Everything else in the provider is either already covered or waiting on preview APIs.

## 2. End-to-end sequence, and who does each step

| Step | What | Tool today | Could be Terraform? |
|---|---|---|---|
| 0.1 | Kubernetes cluster, Postgres, object store, DNS and TLS | Not in the repos; only an AKS name in the tenant file | Yes, with cloud providers. This is outside CIDP, and "cloud independent" means one module per cloud. |
| 0.2 | Keycloak, Ranger, Polaris, SQE | **Compose only** | Yes (`helm_release`) once charts exist. **Missing: charts.** |
| 0.3 | Data service, ClamAV, catalog-fence NetworkPolicies, `sqe.toml` | `DataPlatform` operator CR, or the Helm chart `platform/charts/data` | Yes (`kubernetes_manifest` for the CR, or `helm_release`) |
| 0.4 | Kafka topics and users | Strimzi CRs | Yes (`kubernetes_manifest`) |
| 0.5 | Portal app registration | Argo CD `ai-portal/platform/apps/data/app.yaml` | GitOps already; **add `data` to the tenant's `apps.yaml`** |
| 1.1 | Realm, clients (`portal-data-svc`, `polaris`, `sqe` and others) | Realm JSON import | Yes, with a Keycloak provider. Or keep the JSON and add the client below. |
| 1.2 | Groups (`SG-DataEngineers` and others) | Realm JSON; in production the customer's IdP | Not ours: the provider refers to existing groups |
| 1.3 | **Terraform service principal** (a client-credentials client) | **Nothing** | A Keycloak client with a service account; document it |
| 1.4 | Portal roles `data.view`, `data.operate`, `data.admin` mapped to groups | Portal admin API (`portal-roles.py`, dev only); `permission_map` when standalone | Through the portal's API; out of this provider's scope |
| 1.5 | `portal-data-svc` admin rights (create clients, manage `PRINCIPAL_GROUPS`) | `bootstrap.py phase_keycloak` | Script; could move to a Keycloak provider |
| 2.1 | Object-store users, buckets and policies | `iam-init.sh` (dev), the operator's object-store Job | Operator, or a cloud provider for the bucket |
| 2.2 | Polaris realm and principals; Ranger service-defs and base policies | `bootstrap.py phase_polaris` / `phase_ranger` | Script. **Not in any API**, by design: the service owns Polaris. |
| 2.3 | Storage locations | API `storage_locations_*` (stable, `data.admin`), UI | **Gap → `cidp_storage_location`** |
| 2.4 | SQL engine and Spark gateway URLs, git hosts, git OAuth, rate limits | Env vars (`PORTAL_DATA_*`) | In the Helm values or operator CR, not the API |
| 3.1 | Workspaces | API | `cidp_workspace` ✓ |
| 3.2 | Shared catalogs and bindings | API | `cidp_catalog`, `cidp_catalog_binding` ✓ |
| 3.3 | Schemas, volumes | API | `cidp_schema`, `cidp_volume` ✓ |
| 3.4 | Grants (catalog, schema, table) | API, CLI | `cidp_grant` ✓ |
| 3.5 | Tables | Created by jobs and SQL, not declared | No: tables belong to pipelines (see §5) |
| 3.6 | Table classification and profile | API (stable) | Possible: `cidp_table_classification` (low priority) |
| 4.1 | Projects | API, CLI | `cidp_project` ✓ |
| 4.2 | **Job principal** (`portal-data-sp-<ws>-<project>`) | API `jobs_principal_put` (stable, `data.admin`) | **Gap → `cidp_project_principal`** |
| 4.3 | **Deploy jobs** from the project's git (`project.yml` / `databricks.yml`) | API `jobs_deployment_put`, CLI `cidp jobs deploy` | **Gap → `cidp_project_deployment`** |
| 4.4 | Enable or disable a job | API | `cidp_job` ✓ (adopts; has no create) |
| 4.5 | Project, job and volume permissions (`CAN MANAGE` and others) | API (stable) | Gap: out of scope in TF-2 ("permissions beyond grants") |
| 4.6 | Secret scopes, notification destinations, template repos, workspace limits | API, **preview** | Not allowed until stable |

## 3. Provider coverage of the stable v1 API

**Covered (8 resources, 7 data sources):**
- workspaces;
- shared catalogs, and catalog bindings;
- schemas;
- volumes;
- grants on catalog, schema and table;
- projects;
- the job `enabled` flag;
- the read-only lists of the above.

**Stable, configuration-like, not covered:**

| Operations | Proposed resource | Value | Effort | Note |
|---|---|---|---|---|
| `storage_locations_*` (list, create, update, delete) | `cidp_storage_location` | **High.** Catalogs and schemas refer to it by name; today it is created by hand | S | `data.admin`; keyed create; has PATCH |
| `jobs_principal_get/put/delete` | `cidp_project_principal` | **High.** Jobs with `run_as: service_principal` are held with `disabled_reason = needs_principal` until it exists | S | `data.admin`. The service creates the Keycloak client `portal-data-sp-<ws>-<project>` and keeps its secret in its own store; no API returns the secret, so nothing secret reaches state (`job_principals.py`) |
| `jobs_deployment_get/put/delete`, `…/validate` | `cidp_project_deployment` (git ref, target) | **High.** Turns `cidp_job` from "adopt" into a full lifecycle; `validate` fits plan time | M | `CAN MANAGE` on the project. Decide whether the git commit is an input or drift. |
| `projects_permissions_get/update` | `cidp_project_permissions` | Medium | S | Spec TF-2 puts this out of scope; needs a spec change |
| `jobs_permissions_get/update` | `cidp_job_permissions` | Medium | S | Same |
| `volumes_permissions_get/update` | `cidp_volume_permissions` | Medium | S | Same |
| `tables_classification_put`, `tables_profile_put` | `cidp_table_classification` | Low to medium (governance) | S | Tables are not managed, so this would decorate an object made elsewhere |
| `saved_queries_*` | `cidp_saved_query` | Low | S | User content rather than platform config |
| `POST /workspaces/{ws}/catalogs` (workspace-scoped catalog create) | an argument on `cidp_catalog` | Low | S | `data.admin` or the workspace admin group; the catalog is owned by the workspace |
| `lineage_events_ingest`, audit ingest, run-now, volume files, project files, commit | none | none | | Operations, not configuration |

**Preview only (not allowed under the rules):** secret scopes and secrets, notification destinations, template repos, workspace limits and session pip, lineage producers, glossary, contracts and quality, `/me` secrets, git credentials, jobs identity, project templates. Each becomes a candidate once it is marked stable. **Secret scopes and notification destinations are the most-wanted of these**, because jobs need them on day one.

## 4. Comparison with the Chameleon provider

Chameleon had 33 resources, about 36 data sources and 1 ephemeral. Most of them do not carry over, for structural reasons:

| Chameleon | CIDP | Why |
|---|---|---|
| `warehouse`, `storage_bucket`, `principal`, `principal_role`, `principal_role_assignment`, `catalog_role`, `catalog_role_assignment` | none | The service owns Polaris. Raw Polaris objects are not exposed. Storage is the stable `storage_locations` API (→ gap). |
| `namespace` | `cidp_schema` | Same concept |
| `table`, `table_load` | none | Tables come from pipelines; loads are operations, not state |
| `grant` (SQL GRANT/REVOKE) | `cidp_grant` | Through the governance API, authoritative per principal |
| `user`, `keycloak_role`, `service_principal` | none | Identity is outside the API. The project's job principal is the stable `jobs_principal_put` (→ gap). |
| `workspace`, `workspace_catalog_attachment` | `cidp_workspace`, `cidp_catalog_binding` | Same concept |
| `workspace_member`, `workspace_admin` | `viewer_groups`, `admin_group` on `cidp_workspace` | CIDP maps groups and never edits membership |
| `project`, `connection` | `cidp_project` (`git_url`) | Git hosts are platform config (env) |
| `schedule`, `dbt_session`, `dbt_run` | `cidp_job` + deployment (→ gap) | Schedules live in `project.yml` / `databricks.yml`; runs are operations |
| `contract`, `contract_repository`, `quality_run` | none | Contracts and quality are preview. The openspec `data-bundle-resources` adds `quality:` to bundles. |
| Ontology (7) | none | No ontology API in v1 (only a preview glossary) |
| `effective_access`, lineage data sources, ephemeral `query` | none | Explain, lineage and statements exist, mostly preview. They could become data sources later. |

## 5. Overlap with bundles

The platform's own declarative route is the **project bundle**:
- It is a `project.yml` or `databricks.yml` (Databricks-Asset-Bundle compatible) in the project's repository, deployed by the service.
- Today it deploys `resources.jobs` only.
- The openspec `data-bundle-resources` (spec only) adds `schemas:`, `volumes:`, `grants:` (additive, groups only), `quality:` and dbt pipelines.

Draw the line before both grow:
- **Terraform:** the tenant and workspace shell, owned by the platform team. That covers workspaces, catalogs, bindings, storage locations, project creation, job principals, and baseline grants.
- **Bundles:** what a project team ships with its code: jobs, the project's own schemas and volumes, and additive grants.

Two rules follow:
- Do not manage the same schema or grant from both. The provider's grant is authoritative per principal and would revoke what a bundle adds for that principal.
- If `cidp_project_deployment` is built, it should trigger the bundle deploy, not re-declare its jobs.

## 6. Blockers and open questions

1. **Licence (TF0-1).** The repository is now Apache-2.0 (LICENSE added 2026-11-16, "for now"). Still open: the dependency rule. The owner rule allows only MIT or Apache-2.0 dependencies, but the plugin framework is MPL-2.0 and Terraform is BUSL. Every Terraform provider has these, so the rule needs a recorded exception before release.
2. **Trigger.** The scope docs say "Terraform on customer request only" (P17), to be recorded as a task under VPFDATA-607. I did not check Jira for one.
3. **Infrastructure charts.** No production deployment for Polaris, Ranger, SQE, Keycloak or the object store was found in `ai-portal-data` or `ai-portal` (the only `Chart.yaml` files are data, spark-gateway, portal and wiki). It may live in another repo. That is the largest gap overall, and it is not a provider problem.
4. **Terraform service principal.** No realm client exists for it in the quickstart's realm file. A client set up by hand in the dev stack (17 Nov 2026) works; the getting-started guide now says how. Adding one to `realm-portal.json` is an owner decision (realm design). Its rights depend on the configuration: `data.admin` for workspaces, catalogs, storage locations and job principals.
5. **`force` on deletes.** The spec wants a v1 `force` option. Schema delete has one; volume delete always drops files, so the provider guards it on the client side.
6. **Live test.** Done once by hand on 17 Nov 2026 against the quickstart (see §7): apply, an empty plan and destroy of the getting-started layout, 9 resources. A `TF_ACC` run in CI is still open. Before that, all tests ran against the in-repo fake. The privilege-name bug fixed today (see §7) shows what the fake can miss. Run one acceptance pass against the quickstart stack before any release.
7. **Group names with `/`.** These would break the grant import ID. Unknown whether the IdP allows them.
8. **`ALL PRIVILEGES` round-trip.** The service expands it only when it evaluates access (`governance.expand`) and appears to return the grant as stored, so it should not drift. This is from reading the code; it has not been tested against a live service.
9. **`-replace` and fixed fields.** `terraform apply -replace` cannot recreate an object whose fixed field changed, because the plan check runs before Terraform turns the update into a replace. `terraform taint` followed by apply works, is tested, and is what the docs say.

## 7. Fixed during this pass

- **Grant privileges.** The service spells privileges with spaces (`USE SCHEMA`); the provider, the examples and the fake used `USE_SCHEMA`, which the service rejects with 422. Now:
  - the spaced names are validated at plan time;
  - the fake checks privileges per securable type;
  - the docs have the matrix.
- **Volume `comment` and `owner_group`, and schema `location_name`.** These used to force a replace. With `force_destroy = true`, a comment edit would have deleted every file or table. They now fail the plan, like the other fields that are fixed at create.
- **The advice for recreating an object.** It said `terraform apply -replace`, which the plan check refuses. It now says `terraform taint` and apply, and a test covers that path.

- **Live run, 17 Nov 2026** (the quickstart, the getting-started layout with a workspace, two schemas, a volume, two grants, a project, a shared catalog and a binding):
  - the first apply of a new service principal got 503 and 403 on its first schemas. The 503 was a race in the data service's first-request provisioning (Ranger user created by parallel requests); a fix with unit tests is on the data service's branch `ranger-user-race` (VPFDATA-847), not yet run live. The 403 is the catalog seeing the new policies late (the retried schema got through after 32 s); a second apply converges, and the guide says so;
  - `terraform destroy` failed with 412 on the workspace, and then, on the next try, on the fixed-field check for `viewer_groups`. One cause: the service derives a workspace's viewers from the grants in its catalog (design G5), the destroyed `cidp_grant` on the home catalog was the analysts' last one, so `viewer_groups` became `[]` and the workspace's ETag (a hash of its JSON) moved. Two provider changes: the workspace retries a 412 once when none of its managed fields changed, as the catalog already did (`TestTF4_1_WorkspaceDestroyAfterChildrenChangedItsTag`), and the provider keeps the configured `viewer_groups` rather than the derived one (`TestTF4_1_WorkspaceViewersFollowGrants`); the drift guide explains it. Whether the v1 API should return a derived value for a field it takes on create is a question for the owner;
  - the clean cycle with the provider fixes, by the now-provisioned principal: 9 created in 7 s, an empty plan, 9 destroyed in 3 s.

## 8. Recommended order

1. **Before anything else:** record the TF0-1 exception for the MPL-2.0 plugin libraries and the BUSL Terraform CLI. The repository's own licence is settled (Apache-2.0).
2. **Infrastructure (largest gap, not this repo):**
   - Helm charts, or chosen upstream charts, for Polaris, Ranger, SQE and Keycloak.
   - A per-cloud module for Postgres, the object store and the cluster.
   - Add `data` to the tenant `apps.yaml`.
3. **Identity:**
   - A documented Terraform client in the realm.
   - Move `bootstrap.py phase_keycloak` and the role mapping into the realm import or a Keycloak provider.
4. **Provider P1:**
   - `cidp_storage_location`;
   - `cidp_project_principal`;
   - `cidp_project_deployment`, with `validate` at plan time.
   - Each needs fake support first, per the repo rules.
5. **Provider P2** (needs a spec change for "permissions beyond grants"): project, job and volume permissions.
6. **Provider P3:** table classification, saved queries; data sources for explain and lineage once they are stable.
7. **When stable:** secret scopes and notification destinations.
8. **Before the first release:** an acceptance run against the quickstart stack (`TF_ACC`), CI, SECURITY.md and CHANGELOG.
