resource "cidp_storage_location" "landing" {
  name = "landing"
  url  = "s3://acme-lake/landing"
}

# Workspace administrators in finance-admins may create external volumes
# over the location.
resource "cidp_storage_location_grant" "finance" {
  storage_location = cidp_storage_location.landing.name
  group            = "finance-admins"
  privileges       = ["CREATE EXTERNAL VOLUME"]
}
