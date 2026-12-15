#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Semgrep SAST in its pinned container, failing on ERROR (high) severity findings.
# Rules excluded repository-wide are listed in .security/semgrep-exclude-rules.txt;
# a single false positive is silenced in the code with a `nosemgrep: <rule-id>` comment.
set -euo pipefail

exclude=()
while read -r rule _; do
  case "$rule" in ''|\#*) continue ;; esac
  exclude+=(--exclude-rule "$rule")
done < .security/semgrep-exclude-rules.txt

mkdir -p reports
if ! docker run --rm -v "$PWD":/src -w /src "semgrep/semgrep:${SEMGREP_VERSION:-1.189.0}" \
     semgrep scan \
       --config p/golang --config p/gosec --config p/dockerfile --config p/github-actions \
       --severity ERROR --error --metrics off \
       "${exclude[@]+"${exclude[@]}"}" \
       --sarif-output reports/semgrep.sarif; then
  echo "::error title=Semgrep::High severity findings (listed above). Fix them, mark a false positive with a 'nosemgrep: <rule-id>' comment, or record a dated exclusion in .security/semgrep-exclude-rules.txt"
  exit 1
fi
