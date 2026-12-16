# AuthFI provider

The AuthFI provider manages the applications of your AuthFI project and who may sign in to them. It signs in
without a key: your CI job proves who it is with its own short-lived OIDC token, and AuthFI exchanges that for an
access token that lasts at most fifteen minutes. Nothing long-lived is stored in your configuration, your state or
your pipeline's secrets.

## Signing in from GitHub Actions

Give the job permission to request its OIDC token and set the project and the client ID of the application the job
signs in as:

```yaml
permissions:
  contents: read
  id-token: write

jobs:
  apply:
    runs-on: ubuntu-latest
    env:
      AUTHFI_PROJECT: acme
      AUTHFI_CLIENT_ID: tf-example
    steps:
      - uses: actions/checkout@v4
      - uses: hashicorp/setup-terraform@v3
      - run: terraform init && terraform apply -auto-approve
```

The provider asks GitHub for a token whose audience is your project's address, exchanges it once, keeps the access
token in memory only, and exchanges a freshly requested CI token again when the access token is within a minute of
expiring.

## Example

```terraform
provider "authfi" {
  project   = "acme"
  client_id = "tf-example"
}
```

## Schema

All settings are optional and can come from the environment.

| Setting | Environment variable | Meaning |
|---|---|---|
| `project` | `AUTHFI_PROJECT` | Your project's slug. |
| `environment` | `AUTHFI_ENVIRONMENT` | `prod` (default) for `https://<project>.authfi.io`, or `np` for `https://<project>.np.authfi.io`. |
| `endpoint` | `AUTHFI_ENDPOINT` | The https origin of your project, used instead of `project` and `environment`, for example a custom domain. |
| `client_id` | `AUTHFI_CLIENT_ID` | The client ID of the application your CI job signs in as. It is an identifier, not a secret. |
| `auth` | | `auto` (default) or `oidc`: sign in with the CI job's OIDC token. |
| `oidc_token_file` | `AUTHFI_OIDC_TOKEN_FILE` | A file holding the job's OIDC token. |

The OIDC token is read from `oidc_token_file` or `AUTHFI_OIDC_TOKEN_FILE`, then from `AUTHFI_OIDC_TOKEN`, then
requested from GitHub Actions. The provider talks to your project over https only.

The provider has no setting that takes a credential: a value written in configuration would be saved in plans.
`AUTHFI_API_KEY` and `AUTHFI_TENANT` are not used.
