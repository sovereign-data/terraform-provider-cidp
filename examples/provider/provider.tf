terraform {
  required_providers {
    cidp = {
      source  = "sovereign-data/cidp"
      version = "~> 0.1"
    }
  }
}

# The provider signs in as a service principal (OAuth2 client credentials).
# The secret is read from CIDP_CLIENT_SECRET only; host and client_id can
# also come from CIDP_HOST and CIDP_CLIENT_ID.
provider "cidp" {
  host      = "https://portal.example.com"
  client_id = "terraform-ci"
}
