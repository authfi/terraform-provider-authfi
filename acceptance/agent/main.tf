# Acceptance test: register one agent in a test project, read it back, and let the runner remove it by its id.
# The provider reads AUTHFI_PROJECT, AUTHFI_ENVIRONMENT and AUTHFI_CLIENT_ID from the environment and signs in
# with the CI job's OIDC token: nothing here is a credential.

terraform {
  required_providers {
    authfi = { source = "authfi/authfi" }
  }
}

variable "agent_name" {
  type        = string
  description = "A name unique to this run."
}

variable "approval_group_id" {
  type        = string
  description = "The group accountable for the agent."
}

variable "issuer_id" {
  type        = string
  description = "The id of the trusted sign-in source the agent's binding names."
}

variable "binding_subject" {
  type        = string
  description = "The workload subject the agent is bound to."
}

provider "authfi" {}

resource "authfi_agent" "test" {
  name              = var.agent_name
  type              = "autonomous"
  approval_group_id = var.approval_group_id
  description       = "Created by the acceptance workflow and removed at the end of the run."

  binding {
    kind           = "oidc"
    oidc_issuer_id = var.issuer_id
    oidc_subject   = var.binding_subject
  }
}

data "authfi_agent" "readback" {
  id = authfi_agent.test.id
}

output "agent_id" {
  value = authfi_agent.test.id
}

output "readback_name" {
  value = data.authfi_agent.readback.name
}
