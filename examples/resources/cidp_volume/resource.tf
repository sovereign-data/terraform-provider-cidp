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
}

resource "cidp_volume" "landing" {
  workspace = cidp_schema.raw.workspace
  catalog   = cidp_schema.raw.catalog
  schema    = cidp_schema.raw.name
  name      = "landing"
  comment   = "Uploaded source files"
}

# An external volume over files a producer writes below a storage location.
resource "cidp_storage_location" "drop" {
  name = "drop"
  url  = "s3://acme-lake/drop"
}

resource "cidp_volume" "orders" {
  workspace        = cidp_schema.raw.workspace
  catalog          = cidp_schema.raw.catalog
  schema           = cidp_schema.raw.name
  name             = "orders"
  volume_type      = "EXTERNAL"
  storage_location = cidp_storage_location.drop.name
  storage_path     = "orders/eu"
}
