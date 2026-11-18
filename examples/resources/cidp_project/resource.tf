resource "cidp_workspace" "finance" {
  slug          = "finance"
  display_name  = "Finance"
  viewer_groups = ["finance-analysts"]
  admin_group   = "finance-admins"
}

resource "cidp_project" "etl" {
  workspace   = cidp_workspace.finance.slug
  slug        = "etl"
  name        = "Finance ETL"
  description = "Nightly loads into the raw schema"
  owner_group = "finance-admins"
  git_url     = "https://git.example.com/finance/etl.git"
  branch      = "main"
}
