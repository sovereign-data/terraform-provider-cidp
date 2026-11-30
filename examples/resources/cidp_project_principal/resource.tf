resource "cidp_project" "etl" {
  workspace = "finance"
  slug      = "etl"
}

# The Keycloak client the project's `run_as: service_principal` jobs run as.
# One of the groups needs CAN RUN on the project.
resource "cidp_project_principal" "etl" {
  workspace = cidp_project.etl.workspace
  project   = cidp_project.etl.slug
  groups    = ["finance-analysts"]
}

# Service-principal jobs are held until the principal exists.
resource "cidp_job" "sync" {
  workspace  = cidp_project.etl.workspace
  project    = cidp_project.etl.slug
  name       = "sync"
  enabled    = true
  depends_on = [cidp_project_principal.etl]
}
