resource "cidp_workspace" "finance" {
  slug          = "finance"
  display_name  = "Finance"
  viewer_groups = ["finance-analysts"]
  admin_group   = "finance-admins"
}

resource "cidp_catalog" "reference" {
  name        = "reference"
  owner_group = "data-admins"
  isolation   = "isolated"
}

resource "cidp_catalog_binding" "finance_reference" {
  catalog   = cidp_catalog.reference.name
  workspace = cidp_workspace.finance.slug
  binding   = "read_only"
}
