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
    oidc_issuer_id = "iss_github_actions" # the id of your project's trusted GitHub Actions issuer
    oidc_subject   = "repo:acme/deploy:ref:refs/heads/main"
    oidc_claims = {
      environment = "production"
    }
  }
}

output "deploy_agent_id" {
  value = authfi_agent.deploy.id
}
