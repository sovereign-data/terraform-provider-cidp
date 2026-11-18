data "cidp_jobs" "etl" {
  workspace = "finance"
  project   = "etl"
}

output "disabled_jobs" {
  value = [for j in data.cidp_jobs.etl.jobs : j.name if !j.enabled]
}
