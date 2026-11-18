---
page_title: "Getting started"
subcategory: ""
description: |-
  Set up a workspace with a schema, a landing volume, a project and read access for analysts.
---

# Getting started

This guide builds a small but complete setup for a finance team:

* a **workspace** `finance`, which comes with its own home catalog;
* a **schema** `raw` for loaded data and a **schema** `reporting` for analysts;
* a **volume** `landing` for uploaded source files;
* read access for the `finance-analysts` group on `reporting`;
* an ETL **project** backed by a git repository;
* a shared **catalog** `reference`, bound read-only into the workspace.

## Before you start

You need:

* the portal URL, and a service principal (client id and secret) from the platform team. see Authentication on the provider page;
* the groups `finance-admins`, `finance-analysts` and `data-admins` in the identity provider. The provider maps groups, it does not create them;
* the `data.admin` permission for the service principal: creating a workspace or a shared catalog needs it;
* the service principal as a member of `finance-admins`: a project's `owner_group` must be a group of the workspace that the caller is in.

### The service principal in Keycloak

The platform team creates it as a client of the portal's realm:

1. **A confidential client**, for example `terraform-ci`, with client authentication on and only the
   **service accounts** flow enabled (no standard flow, no direct access grants).
2. **Its default client scopes** include the realm's audience scope for the data API, so the token carries the
   `portal-data` audience, and the `groups` scope, so it carries the service account's groups.
3. **Its service account** (`service-account-terraform-ci`) is a member of a group that the deployment maps to
   `data.admin`, and of the groups named as `admin_group` or `owner_group` in your configuration.

The client secret goes into your CI's secret store and reaches Terraform as `CIDP_CLIENT_SECRET`. Never put it in
a `.tf` file.

## Configuration

```terraform
terraform {
  required_providers {
    cidp = {
      source  = "sovereign-data/cidp"
      version = "~> 0.1"
    }
  }
}

# Host, client id and secret come from CIDP_HOST, CIDP_CLIENT_ID and
# CIDP_CLIENT_SECRET.
provider "cidp" {}

# The workspace, with its home catalog.
resource "cidp_workspace" "finance" {
  slug          = "finance"
  display_name  = "Finance"
  viewer_groups = ["finance-analysts"]
  admin_group   = "finance-admins"
}

# Loaded data, and the tables analysts read.
resource "cidp_schema" "raw" {
  workspace = cidp_workspace.finance.slug
  catalog   = cidp_workspace.finance.home_catalog
  name      = "raw"
}

resource "cidp_schema" "reporting" {
  workspace = cidp_workspace.finance.slug
  catalog   = cidp_workspace.finance.home_catalog
  name      = "reporting"
}

# A folder for uploaded source files.
resource "cidp_volume" "landing" {
  workspace = cidp_schema.raw.workspace
  catalog   = cidp_schema.raw.catalog
  schema    = cidp_schema.raw.name
  name      = "landing"
  comment   = "Uploaded source files"
}

# Analysts can use the catalog and read the reporting schema.
resource "cidp_grant" "analysts_catalog" {
  workspace      = cidp_workspace.finance.slug
  securable_type = "catalog"
  full_name      = cidp_workspace.finance.home_catalog
  principal      = "finance-analysts"
  privileges     = ["USE CATALOG"]
}

resource "cidp_grant" "analysts_reporting" {
  workspace      = cidp_workspace.finance.slug
  securable_type = "schema"
  full_name      = cidp_schema.reporting.full_name
  principal      = "finance-analysts"
  privileges     = ["USE SCHEMA", "SELECT"]
}

# The ETL code and its job definitions.
resource "cidp_project" "etl" {
  workspace   = cidp_workspace.finance.slug
  slug        = "etl"
  name        = "Finance ETL"
  owner_group = "finance-admins"
  git_url     = "https://git.example.com/finance/etl.git"
  branch      = "main"
}

# Shared reference data, bound read-only into the workspace.
resource "cidp_catalog" "reference" {
  name        = "reference"
  owner_group = "data-admins"
  comment     = "Reference data shared across workspaces"
  isolation   = "isolated"
}

resource "cidp_catalog_binding" "finance_reference" {
  catalog   = cidp_catalog.reference.name
  workspace = cidp_workspace.finance.slug
  binding   = "read_only"
}
```

## Apply

```shell
export CIDP_HOST="https://portal.example.com"
export CIDP_CLIENT_ID="terraform-ci"
export CIDP_CLIENT_SECRET="..."

terraform init
terraform plan
terraform apply
```

The first apply of a **new** service principal can fail on its first schema with `403 ... not authorized for op
'CREATE_NAMESPACE'`. On its first request the service registers the principal with the catalog and the policy
engine, and the catalog can take some time to see the new policies (32 seconds when we tried it). Run `terraform apply` again: it picks
up where it stopped. Later applies by the same principal do not hit this.

## Deploying jobs

Jobs are not created by Terraform. They are defined in the project's repository (`project.yml` or `databricks.yml`) and deployed by the service, for example with `cidp jobs deploy`. Once a job is deployed, `cidp_job` can take it over and set whether it runs:

```terraform
resource "cidp_job" "nightly_load" {
  workspace = cidp_project.etl.workspace
  project   = cidp_project.etl.slug
  name      = "nightly-load"
  enabled   = true
}
```

## Tearing down

`terraform destroy` removes the objects in the reverse order of their dependencies: grants, bindings, volumes,
schemas and projects first, then the catalogs and the workspace. Revoking a viewer group's last grant changes the
workspace's viewers, and with them its version (ETag); see "Workspace viewers follow the grants" in the drift guide.
The provider checks that none of the fields it manages changed and retries the delete once.

`terraform destroy` refuses to drop a schema that holds tables, or a volume that holds files. That is on purpose. To delete them with their data, set `force_destroy = true` on those resources, run `terraform apply`, and then `terraform destroy`.
