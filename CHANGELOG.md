# Changelog

All notable changes to this provider. It follows [Semantic Versioning](https://semver.org): before 1.0 a minor
version may break, but only with an entry here.

## Unreleased

- The provider signs in with the OIDC token of the CI job (keyless). `api_key` and `tenant` are removed.
- `authfi_application` covers the full OIDC application: PKCE, scopes, the groups claim, ES256 or RS256 tokens and the
  groups that may sign in. The secret is the write-only `client_secret_wo`; the stored `client_secret` attribute is removed.
- New data source `authfi_group`.

Nothing is released yet. The first release entry is written with the provider that is built on the public project
API, and a version tag is refused by the release workflow until `CHANGELOG.md` has a section for it.
