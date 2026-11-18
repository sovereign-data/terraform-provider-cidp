data "cidp_catalogs" "all" {}

output "isolated_catalogs" {
  value = [for c in data.cidp_catalogs.all.catalogs : c.name if c.isolation == "isolated"]
}
