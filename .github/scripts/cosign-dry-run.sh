#!/usr/bin/env bash
# Stands in for cosign in the Release workflow's dry-run job, and only there.
#
# The dry run has no OIDC token, so it cannot sign keyless like the release
# job. This shim keeps .goreleaser.yaml's signing arguments unchanged and adds,
# to sign-blob only, a throwaway key generated for the run and a signing config
# with no services, so nothing goes to a transparency log or timestamp
# authority.
#
# Two commands are allowed: sign-blob (called by goreleaser) gets the
# throwaway key; verify-blob (called by goreleaser-action to check its own
# download) passes through unchanged. Anything else is refused.
#
# COSIGN_DRYRUN_DIR holds, under fixed names: real-cosign (the real binary),
# dry-run.key (no password) and no-services.json (the signing config).
set -euo pipefail

dir="${COSIGN_DRYRUN_DIR:?folder with real-cosign, dry-run.key and no-services.json}"

case "${1:-}" in
  sign-blob)
    shift
    COSIGN_PASSWORD="" exec "$dir/real-cosign" sign-blob \
      --key="$dir/dry-run.key" \
      --signing-config="$dir/no-services.json" \
      "$@"
    ;;
  verify-blob)
    exec "$dir/real-cosign" "$@"
    ;;
  *)
    echo "cosign-dry-run: only sign-blob and verify-blob are supported, got: ${1:-<none>}" >&2
    exit 2
    ;;
esac
