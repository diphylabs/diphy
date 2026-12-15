#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Scans for secrets with gitleaks in its pinned container:
#   pull request         the commits the pull request adds (base..head)
#   push                 the commits pushed (before..after)
#   schedule / dispatch  the whole history
# Known false positives are listed by fingerprint in .security/gitleaks-ignore.
set -euo pipefail

zero=0000000000000000000000000000000000000000
range=""
case "${EVENT:-}" in
  pull_request) range="${PR_BASE}..${PR_HEAD}" ;;
  push)
    if [ -n "${PUSH_BEFORE:-}" ] && [ "$PUSH_BEFORE" != "$zero" ] && git cat-file -e "${PUSH_BEFORE}^{commit}" 2>/dev/null; then
      range="${PUSH_BEFORE}..${GITHUB_SHA}"
    fi ;;
esac

mkdir -p reports
args=(git --redact --no-banner --verbose
      --gitleaks-ignore-path /repo/.security/gitleaks-ignore
      --report-format sarif --report-path /repo/reports/gitleaks.sarif)
if [ -n "$range" ]; then
  echo "gitleaks: scanning $range"
  args+=(--log-opts="$range")
else
  echo "gitleaks: scanning the whole history"
fi

if ! docker run --rm --user "$(id -u):$(id -g)" -v "$PWD":/repo \
     "ghcr.io/gitleaks/gitleaks:${GITLEAKS_VERSION:-v8.30.1}" "${args[@]}" /repo; then
  echo "::error title=gitleaks::Secrets found (listed above, redacted). Remove and rotate them; if one is a false positive, add its Fingerprint to .security/gitleaks-ignore with a comment"
  exit 1
fi
