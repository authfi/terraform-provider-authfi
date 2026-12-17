# authfi_agent (data source)

Reads an agent of your project by its id.

## Example

```terraform
data "authfi_agent" "deploy" {
  id = "agt_0123456789abcdef"
}

output "deploy_agent_status" {
  value = data.authfi_agent.deploy.status
}
```

## Schema

### Required

- `id` (String) The agent's id, beginning `agt_`.

### Read-only

- `name` (String) The agent's name.
- `type` (String) The kind of agent.
- `status` (String) Whether the agent may sign in: `active`, `stopped`, `suspended` or `revoked`.
- `approval_group_id` (String) The id of the group accountable for the agent.
- `framework` (String) The framework the agent is built with.
- `framework_version` (String) The version of the framework.
- `description` (String) What the agent does.
- `created_by` (String) Who registered the agent.
