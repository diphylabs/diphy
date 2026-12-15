#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Publishes a release: copies each scanned image from the job's registry
# (localhost:5000/<target><suffix>:ci) to ghcr.io/<owner>/<repo>/<target>, byte for byte, so the
# digest published is the digest scanned. Runs on a vMAJOR.MINOR.PATCH[-pre] tag, which gives
#   MAJOR.MINOR.PATCH[-pre]  sha-<7 hex>  and, when not a pre-release, MAJOR.MINOR and latest
# each followed by the suffix (receiver:1.2.0-arm64, receiver:latest-arm64).
# Writes each image it publishes to reports/published.sha256 ("<digest hex>  <image>", the
# shasum format), from which the release job attests where the images came from.
#   publish-images.sh SUFFIX TARGET...
# Logs in to ghcr.io as GHCR_USER with GHCR_TOKEN (kept in REGISTRY_AUTH_FILE). Needs skopeo,
# installed when the runner lacks it.
set -euo pipefail
suffix=$1
shift

ref=${GITHUB_REF_NAME:?}
if ! [[ "$ref" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "::error::Release tags are vMAJOR.MINOR.PATCH (v1.2.0, v1.3.0-rc.1); $ref is not one, so nothing is published"
  exit 1
fi
tags=("${ref#v}" "sha-${GITHUB_SHA::7}")
[ -n "${BASH_REMATCH[4]}" ] || tags+=("${BASH_REMATCH[1]}.${BASH_REMATCH[2]}" latest)

command -v skopeo > /dev/null || { sudo apt-get update -q && sudo apt-get install -y -q skopeo; }
skopeo login ghcr.io --username "${GHCR_USER:?}" --password-stdin <<< "${GHCR_TOKEN:?}"

dest=ghcr.io/${GITHUB_REPOSITORY,,}
mkdir -p reports
: > reports/published.sha256
for t in "$@"; do
  src=docker://localhost:5000/$t$suffix:ci
  digest=$(skopeo inspect --tls-verify=false --format '{{.Digest}}' "$src")
  for tag in "${tags[@]}"; do
    skopeo copy --quiet --src-tls-verify=false --preserve-digests --retry-times 3 \
      "$src" "docker://$dest/$t:$tag$suffix"
    echo "- \`$dest/$t:$tag$suffix\` ($digest)" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
  done
  echo "${digest#sha256:}  $dest/$t" >> reports/published.sha256
  echo "published $t$suffix $digest as ${tags[*]/%/$suffix}"
done
