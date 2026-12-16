terraform {
  required_version = ">= 1.11"
  required_providers {
    authfi = {
      source  = "authfi/authfi"
      version = "~> 0.1"
    }
  }
}

# The provider signs in with the OIDC token of your CI job: there is no key to store.
# In GitHub Actions, give the job `permissions: id-token: write`.
provider "authfi" {
  project   = "acme"       # or set AUTHFI_PROJECT
  client_id = "tf-example" # the client ID of the application your CI job signs in as, or AUTHFI_CLIENT_ID
}
