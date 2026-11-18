data "cidp_catalog_bindings" "reference" {
  catalog = "reference"
}

output "bound_workspaces" {
  value = data.cidp_catalog_bindings.reference.bindings[*].workspace
}
