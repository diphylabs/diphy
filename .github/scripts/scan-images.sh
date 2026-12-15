#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Scans the images bake-file.sh pushed to the job's registry (localhost:5000/<target><suffix>:ci)
# with Trivy, four at a time, then gates each one like trivy-gate.sh: it fails if any image has
# a finding at the gate's severities that .security/trivy-ignore.yaml does not cover.
#   scan-images.sh SUFFIX TARGET...
# Writes reports/images/<target><suffix>/trivy-image.json and sbom.cdx.json (CycloneDX).
#
# The vulnerability database is fetched once, then only read. Parallel scans keep their layer
# cache in memory: Trivy's on-disk layer cache takes one process at a time.
set -euo pipefail
suffix=$1
shift
here=$(dirname "$0")
export suffix here

"$here/trivy.sh" image --download-db-only --quiet

# shellcheck disable=SC2329 # run by xargs below
scan_one() {
  local t=$1 dir=reports/images/$1$suffix img=localhost:5000/$1$suffix:ci
  mkdir -p "$dir"
  if "$here/trivy.sh" image --skip-db-update --cache-backend memory --image-src remote --insecure \
       --scanners vuln,secret --list-all-pkgs --format json --output "$dir/trivy-image.json" \
       --exit-code 0 --quiet "$img" > "$dir/scan.log" 2>&1 \
     && "$here/trivy.sh" convert --format cyclonedx --output "$dir/sbom.cdx.json" "$dir/trivy-image.json" \
       >> "$dir/scan.log" 2>&1; then
    echo "scanned $t$suffix"
  else
    echo "::error title=Trivy: image $t$suffix::The scan did not run"
    cat "$dir/scan.log"
    return 1
  fi
}
export -f scan_one

status=0
printf '%s\n' "$@" | xargs -P 4 -I{} bash -c 'scan_one "$@"' _ {} || status=1

for t in "$@"; do
  report=reports/images/$t$suffix/trivy-image.json
  [ -f "$report" ] || { status=1; continue; }
  echo "::group::image $t$suffix"
  "$here/trivy-gate.sh" "$report" "image $t$suffix" || status=1
  echo "::endgroup::"
done
exit "$status"
