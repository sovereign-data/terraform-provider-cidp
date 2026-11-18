data "cidp_projects" "finance" {
  workspace = "finance"
}

output "projects" {
  value = data.cidp_projects.finance.projects[*].slug
}
