# authfi_application

Manages an OAuth application of your project. The application's secret is supplied through the write-only
`client_secret_wo`, so it never enters the plan or the state. Write-only attributes need Terraform 1.11 or later.

## Example

A confidential web application for Argo CD, with the secret generated as an ephemeral value and shared with Vault:

```terraform
data "authfi_group" "staff" {
  name = "staff"
}

data "authfi_group" "admins" {
  name = "Super Admins"
}

ephemeral "random_password" "argocd_oidc" {
  length  = 64
  special = false
}

resource "authfi_application" "argocd" {
  name     = "Argo CD"
  app_type = "web"

  callback_urls  = ["https://argocd.example.com/auth/callback"]
  allowed_scopes = ["openid", "profile", "email", "groups"]
  groups_claim   = true

  id_token_signed_response_alg     = "ES256"
  access_token_signed_response_alg = "ES256"

  allowed_group_ids = [
    data.authfi_group.staff.id,
    data.authfi_group.admins.id,
  ]

  client_secret_wo         = ephemeral.random_password.argocd_oidc.result
  client_secret_wo_version = 1
}

resource "vault_kv_secret_v2" "argocd_oidc" {
  mount = "secret"
  name  = "acme/argocd/oidc"

  data_json_wo = jsonencode({
    client_id     = authfi_application.argocd.client_id
    client_secret = ephemeral.random_password.argocd_oidc.result
  })
  data_json_wo_version = authfi_application.argocd.client_secret_wo_version
}
```

The complete example, with the GitHub Actions workflow, is in `examples/argocd`.

## Schema

### Required

- `name` (String) The application's name.

### Optional

- `app_type` (String) `web`, `spa`, `native` or `m2m`. Default `web`. Changing it replaces the application.
- `callback_urls` (Set of String) The redirect URIs the application may use.
- `pkce_required` (Boolean, Deprecated) PKCE (S256) is required of every application, so this is always `true`. Remove it from the configuration; setting it to `false` is refused.
- `allowed_scopes` (Set of String) The most scopes a sign-in may be granted, for example `openid profile email groups`. Empty keeps the project's default.
- `groups_claim` (Boolean) Whether the application's tokens carry the person's groups. Default `true`.
- `id_token_signed_response_alg` (String) `ES256` (default) or `RS256`.
- `access_token_signed_response_alg` (String) `ES256` (default) or `RS256`.
- `allowed_group_ids` (Set of String) The ids of the groups that may sign in. Use the `authfi_group` data source to get an id from a name. Left out, who may sign in is not managed by Terraform.
- `client_secret_wo` (String, Sensitive, Write-only) The application's secret. Required for `web` and `m2m`; not used by `spa` and `native`. It is 43 to 128 characters of letters, digits and `-._~`. It is sent once and never stored.
- `client_secret_wo_version` (Number) Change this number to rotate the secret to the current value of `client_secret_wo`.

### Read-only

- `id` (String) The application's id.
- `client_id` (String) The OAuth client ID.

## Secrets

Generate the secret with an ephemeral `random_password` and pass it to `client_secret_wo`. The secret is sent in the
request that creates the application, or in the request that rotates it when `client_secret_wo_version` changes, and
in no other request. It is never written to the plan, the state or the logs.

A `web` or `m2m` application without `client_secret_wo` is refused when the configuration is validated.

## Import

```shell
terraform import authfi_application.argocd <application id>
```
