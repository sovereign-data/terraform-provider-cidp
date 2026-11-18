resource "cidp_catalog" "reference" {
  name        = "reference"
  owner_group = "data-admins"
  comment     = "Reference data shared across workspaces"
  isolation   = "isolated"
}
