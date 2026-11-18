resource "cidp_workspace" "finance" {
  slug          = "finance"
  display_name  = "Finance"
  viewer_groups = ["finance-analysts"]
  admin_group   = "finance-admins"
}

resource "cidp_schema" "raw" {
  workspace = cidp_workspace.finance.slug
  catalog   = cidp_workspace.finance.home_catalog
  name      = "raw"

  # Destroy fails while the schema holds tables. Set to true to drop it
  # with its tables.
  force_destroy = false
}
