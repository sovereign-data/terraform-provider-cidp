data "cidp_storage_locations" "all" {}

output "unused_locations" {
  value = [for l in data.cidp_storage_locations.all.storage_locations : l.name if l.catalogs == 0 && l.schemas == 0]
}
