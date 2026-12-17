# Acceptance tests

`agent/` registers one agent in a test project and reads it back. `run.sh apply` runs it and `run.sh cleanup` removes
the agent by the id it recorded, even when the run failed. The provider signs in with the CI job's own OIDC token, so
no credential is involved.

The `acceptance-agent` workflow runs it by hand, from `main`, in the protected GitHub environment `agent-acceptance`. It
reads the test project from repository variables: `AUTHFI_TEST_PROJECT`, `AUTHFI_TEST_ENVIRONMENT`,
`AUTHFI_TEST_CLIENT_ID`, `AUTHFI_TEST_ISSUER_ID` and `AUTHFI_TEST_APPROVAL_GROUP_ID`.
