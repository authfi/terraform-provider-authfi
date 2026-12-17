#!/usr/bin/env bash
# Runs the agent acceptance test against a test project and always removes what it made.
#   run.sh apply     registers the agent, checks the read-back, records the agent id in $ID_FILE
#   run.sh cleanup   removes the agent by its id, whatever state apply left behind, then checks it is gone
# Needs: terraform, AUTHFI_PROJECT, AUTHFI_CLIENT_ID (and optionally AUTHFI_ENVIRONMENT), the job's OIDC token
# environment, TF_CLI_CONFIG_FILE pointing at the built provider, and the TF_VAR_* of acceptance/agent/main.tf.
set -euo pipefail

dir="$(cd "$(dirname "$0")/agent" && pwd)"
work="${ACCEPTANCE_WORK:?set ACCEPTANCE_WORK to a scratch directory}"
state="$work/terraform.tfstate"
id_file="${ID_FILE:-$work/agent.id}"
mkdir -p "$work"
export TF_IN_AUTOMATION=1 TF_INPUT=0

tf() { local c="$1"; shift; terraform -chdir="$dir" "$c" -no-color "$@"; }

apply() {
  # The agent id is written the moment it exists, before any check can fail.
  if tf apply -auto-approve -state="$state"; then rc=0; else rc=$?; fi
  terraform -chdir="$dir" output -state="$state" -no-color -raw agent_id >"$id_file" 2>/dev/null || true
  [ "$rc" -eq 0 ] || exit "$rc"
  id="$(cat "$id_file")"
  case "$id" in agt_*) ;; *) echo "FAIL: the agent id does not begin agt_" >&2; exit 1 ;; esac
  got="$(terraform -chdir="$dir" output -state="$state" -no-color -raw readback_name)"
  [ "$got" = "$TF_VAR_agent_name" ] || { echo "FAIL: the read-back name differs from the registered name" >&2; exit 1; }
  echo "registered and read back: $id"
}

cleanup() {
  id=""
  [ -s "$id_file" ] && id="$(cat "$id_file")"
  if [ -f "$state" ] && [ -n "$(terraform -chdir="$dir" state list -state="$state" -no-color 2>/dev/null || true)" ]; then
    tf destroy -auto-approve -state="$state"
  elif [ -n "$id" ]; then
    # The state was lost but the id was recorded: adopt the agent by its id, then delete it.
    tf import -state="$state" authfi_agent.test "$id"
    tf destroy -auto-approve -state="$state"
  else
    echo "nothing to clean up"
    return 0
  fi
  if [ -n "$id" ]; then
    # Gone means the id can no longer be read.
    if tf import -state="$work/verify.tfstate" authfi_agent.test "$id" >/dev/null 2>&1; then
      echo "FAIL: agent $id still exists after the clean-up" >&2
      exit 1
    fi
  fi
  echo "removed: ${id:-none recorded}"
}

case "${1:-}" in
  apply) apply ;;
  cleanup) cleanup ;;
  *) echo "usage: run.sh apply|cleanup" >&2; exit 2 ;;
esac
