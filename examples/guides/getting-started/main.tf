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
