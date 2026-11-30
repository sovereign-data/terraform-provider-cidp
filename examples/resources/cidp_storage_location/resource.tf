resource "cidp_storage_location" "landing" {
  name    = "landing"
  url     = "s3://acme-lake/landing"
  comment = "Files dropped by producers"
}

# A catalog whose data lives under the location.
resource "cidp_catalog" "partners" {
  name             = "partners"
  owner_group      = "data-admins"
  storage_location = cidp_storage_location.landing.name
}
