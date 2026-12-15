#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Prints a Trivy JSON report as a table and fails if it holds any finding at the gate's
# severities that .security/trivy-ignore.yaml does not cover.
#   trivy-gate.sh REPORT.json "what was scanned"
set -euo pipefail
report=$1 what=$2
here=$(dirname "$0")

"$here/trivy.sh" convert --scanners vuln,misconfig,secret --format table "$report"
if ! "$here/trivy.sh" convert --scanners vuln,misconfig,secret --format table --exit-code 1 --quiet "$report" > /dev/null; then
  echo "::error title=Trivy: $what::${TRIVY_SEVERITY:-HIGH,CRITICAL} findings in $what (table above). Fix them, or record a justified, dated exception in .security/trivy-ignore.yaml"
  exit 1
fi
echo "Trivy: no ${TRIVY_SEVERITY:-HIGH,CRITICAL} findings in $what"
