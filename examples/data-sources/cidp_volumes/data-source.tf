data "cidp_volumes" "raw" {
  workspace = "finance"
  catalog   = "finance"
  schema    = "raw"
}

output "volumes" {
  value = data.cidp_volumes.raw.volumes[*].full_name
}
