terraform {
  required_providers {
    authfi = {
      source  = "authfi/authfi"
      version = "~> 0.1"
    }
  }
}

provider "authfi" {
  project   = "acme"
  client_id = "tf-example"
}

# The group accountable for the agent; the agent takes its id.
data "authfi_group" "platform" {
  name = "Platform team"
}

# An agent that runs as the "deploy" workflow of acme/deploy on its main branch. It signs in by proving that workload,
# so there is no secret or key to create, store or rotate.
resource "authfi_agent" "deploy" {
  name              = "deploy-bot"
  description       = "Deploys acme services from GitHub Actions"
  framework         = "langgraph"
  framework_version = "0.4"

  approval_group_id = data.authfi_group.platform.id

  binding {
    kind           = "oidc"
    oidc_issuer_id = "3f0c9a52-7d1e-4b8a-9c36-5e2f1a8d4b70" # the id of your trusted GitHub Actions issuer: see the project's trusted sign-in sources in the console
    oidc_subject   = "repo:acme/deploy:ref:refs/heads/main"
    oidc_claims = {
      environment = "production"
    }
  }
}

output "deploy_agent_id" {
  value = authfi_agent.deploy.id
}
