data "cidp_workspaces" "all" {}

output "workspace_slugs" {
  value = data.cidp_workspaces.all.workspaces[*].slug
}
