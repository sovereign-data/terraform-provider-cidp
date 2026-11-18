data "cidp_schemas" "finance" {
  workspace = "finance"
  catalog   = "finance"
}

output "schemas" {
  value = data.cidp_schemas.finance.schemas[*].full_name
}
