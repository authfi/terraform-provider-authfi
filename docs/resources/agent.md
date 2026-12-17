# authfi_agent

Registers an agent in your project. An agent bound to a workload signs in as that workload, for example a GitHub
Actions job, so it has no secret and no key for you to create, store or rotate. The resource has no attribute that
holds a credential.

Changing any setting of the agent, including its binding, replaces it with a new agent.

## Example

An agent that runs as the `main` branch of `acme/deploy` on GitHub Actions, accountable to a group:

```terraform
data "authfi_group" "platform" {
  name = "Platform team"
}

resource "authfi_agent" "deploy" {
  name              = "deploy-bot"
  description       = "Deploys acme services from GitHub Actions"
  framework         = "langgraph"
  framework_version = "0.4"

  approval_group_id = data.authfi_group.platform.id

  binding {
    kind           = "oidc"
    oidc_issuer_id = "3f0c9a52-7d1e-4b8a-9c36-5e2f1a8d4b70"
    oidc_subject   = "repo:acme/deploy:ref:refs/heads/main"
    oidc_claims = {
      environment = "production"
    }
  }
}
```

The complete example is in `examples/agent`.

## Permissions and the Terraform setting

The application your CI job signs in as needs permission to manage agents to register and remove them, and to read
agents to refresh them.

Changes Terraform makes to your project depend on the project's **Changes from Terraform** setting. With it turned on,
Terraform registers and removes agents directly. With it off, AuthFI may hold a change, and Terraform shows why; a
project admin can turn the setting on in the console, or make the change there.

## Import

An agent is imported by its id:

```shell
terraform import authfi_agent.deploy agt_0123456789abcdef
```

The first `binding` in your configuration is recorded on the imported agent. The binding is recorded from your
configuration, so change it there.

## Schema

### Required

- `name` (String) The agent's name. Changing it replaces the agent.
- `approval_group_id` (String) The id of the group accountable for the agent and answerable for its approvals, for
  example from the `authfi_group` data source. Changing it replaces the agent.

### Optional

- `type` (String) The kind of agent. `autonomous`, which is the default.
- `framework` (String) The framework the agent is built with, for example `langgraph`.
- `framework_version` (String) The version of the framework.
- `description` (String) What the agent does, at most 500 characters.
- `binding` (Block) Binds the agent to the workload it runs as. See below.

### Read-only

- `id` (String) The agent's id, beginning `agt_`.
- `created_by` (String) Who registered the agent.

### The `binding` block

- `kind` (String, Required) The kind of workload identity: `oidc`.
- `oidc_issuer_id` (String, Required) The id of a trusted OIDC issuer of the project, for example the one for GitHub Actions.
  It is a UUID, listed among your project's trusted sign-in sources in the console.
- `oidc_subject` (String, Required) The exact subject the workload's token carries, for example
  `repo:acme/deploy:ref:refs/heads/main`. It may end in one `*` to match a prefix.
- `oidc_claims` (Map of String, Optional) Further claims the workload's token must carry, each matched exactly.
