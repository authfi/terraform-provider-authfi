terraform {
  required_version = ">= 1.11"
  required_providers {
    authfi = {
      source  = "authfi/authfi"
      version = "~> 0.1"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.7"
    }
    vault = {
      source  = "hashicorp/vault"
      version = "~> 5.0"
    }
  }
}

provider "authfi" {
  project   = "acme"
  client_id = "tf-example"
}

# Look the groups up by name; the application takes their ids.
data "authfi_group" "staff" {
  name = "staff"
}

data "authfi_group" "admins" {
  name = "Super Admins"
}

# The secret is generated here, used by two resources, and kept in neither the plan nor the state.
ephemeral "random_password" "argocd_oidc" {
  length  = 64
  special = false
}

resource "authfi_application" "argocd" {
  name     = "Argo CD"
  app_type = "web"

  callback_urls  = ["https://argocd.example.com/auth/callback"]
  pkce_required  = true
  allowed_scopes = ["openid", "profile", "email", "groups"]
  groups_claim   = true

  id_token_signed_response_alg     = "ES256"
  access_token_signed_response_alg = "ES256"

  allowed_group_ids = [
    data.authfi_group.staff.id,
    data.authfi_group.admins.id,
  ]

  client_secret_wo         = ephemeral.random_password.argocd_oidc.result
  client_secret_wo_version = 1 # change the number to rotate the secret
}

# Hand the same secret to Vault, again without storing it in the state.
resource "vault_kv_secret_v2" "argocd_oidc" {
  mount = "secret"
  name  = "acme/argocd/oidc"

  data_json_wo = jsonencode({
    client_id     = authfi_application.argocd.client_id
    client_secret = ephemeral.random_password.argocd_oidc.result
  })
  data_json_wo_version = authfi_application.argocd.client_secret_wo_version
}

output "argocd_client_id" {
  value = authfi_application.argocd.client_id
}
