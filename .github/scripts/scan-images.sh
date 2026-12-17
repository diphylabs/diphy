#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Scans the images bake-file.sh pushed to the job's registry (localhost:5000/<target><suffix>:ci)
# with Trivy, four at a time, then gates each one like trivy-gate.sh: it fails if any image has
# a finding at the gate's severities that .security/trivy-ignore.yaml does not cover.
#   scan-images.sh SUFFIX TARGET...
# Writes reports/images/<target><suffix>/trivy-image.json and sbom.cdx.json (CycloneDX).
#
# With PUBLISHED set (ghcr.io/<owner>/<repo>) it scans the published <PUBLISHED>/<target>:latest
# instead, for PLATFORM (linux/amd64, linux/arm64), into reports/rescan/: a pull request that
# changes only the scan rules checks them against what stations run, without building. An image
# not published yet is passed over.
#
# The vulnerability database is fetched once, then only read. Parallel scans keep their layer
# cache in memory: Trivy's on-disk layer cache takes one process at a time.
set -euo pipefail
suffix=$1
shift
here=$(dirname "$0")
published=${PUBLISHED:-} platform=${PLATFORM:-}
if [ -n "$published" ]; then
  [ -n "$platform" ] || { echo "scan-images.sh: PUBLISHED needs PLATFORM" >&2; exit 1; }
  reports=reports/rescan
else
  reports=reports/images
fi
export suffix here published platform reports

"$here/trivy.sh" image --download-db-only --quiet

# shellcheck disable=SC2329 # run by xargs below
scan_one() {
  local t=$1 dir=$reports/$1$suffix img=localhost:5000/$1$suffix:ci from=(--insecure)
  if [ -n "$published" ]; then
    img=$published/$t:latest from=(--platform "$platform")
    local out
    if ! out=$(docker buildx imagetools inspect "$img" 2>&1); then
      if [[ "$out" == *"not found"* ]]; then
        echo "::notice title=Trivy: image $t$suffix::$img is not published yet, so it is not scanned again"
        return 0
      fi
      echo "::error title=Trivy: image $t$suffix::Could not read $img: $out"
      mkdir -p "$dir"
      return 1
    fi
  fi
  mkdir -p "$dir"
  if "$here/trivy.sh" image --skip-db-update --cache-backend memory --image-src remote "${from[@]}" \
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
  report=$reports/$t$suffix/trivy-image.json
  if [ ! -f "$report" ]; then
    [ -n "$published" ] && [ ! -d "$reports/$t$suffix" ] && continue # not published yet
    status=1; continue
  fi
  what="image $t$suffix"; [ -z "$published" ] || what="published image $t$suffix"
  echo "::group::$what"
  "$here/trivy-gate.sh" "$report" "$what" || status=1
  echo "::endgroup::"
done
exit "$status"
