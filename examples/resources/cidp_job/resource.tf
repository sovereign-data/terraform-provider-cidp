# Jobs come from the project's job definitions and are deployed by the
# service. This resource takes over a deployed job and sets whether it runs.
resource "cidp_job" "nightly_load" {
  workspace = "finance"
  project   = "etl"
  name      = "nightly-load"
  enabled   = false
}
