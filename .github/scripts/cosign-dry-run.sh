#!/usr/bin/env bash
# Stands in for cosign in the Release workflow's dry-run job, and only there.
#
# The dry run has no OIDC token, so it cannot sign keyless like the release
# job. This shim keeps .goreleaser.yaml's signing arguments unchanged and adds,
# to sign-blob only, a throwaway key generated for the run and a signing config
# with no services, so nothing goes to a transparency log or timestamp
# authority. Every other cosign command passes through unchanged.
set -euo pipefail

: "${COSIGN_DRYRUN_REAL:?path of the real cosign binary}"
: "${COSIGN_DRYRUN_KEY:?path of the throwaway private key}"
: "${COSIGN_DRYRUN_SIGNING_CONFIG:?path of a signing config with no services}"

if [[ "${1:-}" != "sign-blob" ]]; then
  exec "$COSIGN_DRYRUN_REAL" "$@"
fi
shift

COSIGN_PASSWORD="" exec "$COSIGN_DRYRUN_REAL" sign-blob \
  --key="$COSIGN_DRYRUN_KEY" \
  --signing-config="$COSIGN_DRYRUN_SIGNING_CONFIG" \
  "$@"
