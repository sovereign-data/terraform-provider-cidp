resource "cidp_workspace" "finance" {
  slug          = "finance"
  display_name  = "Finance"
  viewer_groups = ["finance-analysts"]
  admin_group   = "finance-admins"
}

resource "cidp_schema" "reporting" {
  workspace = cidp_workspace.finance.slug
  catalog   = cidp_workspace.finance.home_catalog
  name      = "reporting"
}

# The analysts' direct privileges on the schema, and nothing else.
resource "cidp_grant" "analysts_read" {
  workspace      = cidp_workspace.finance.slug
  securable_type = "schema"
  full_name      = "${cidp_schema.reporting.catalog}.${cidp_schema.reporting.name}"
  principal      = "finance-analysts"
  privileges     = ["USE SCHEMA", "SELECT"]
}
