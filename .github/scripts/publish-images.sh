#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Publishes a release: copies each scanned image from the job's registry
# (localhost:5000/<target><suffix>:ci) to ghcr.io/<owner>/<repo>/<target>, byte for byte, so the
# digest published is the digest scanned. Runs on a release tag and tags each image as
# release-tags.sh lists (1.2.0, sha-abc1234, 1.2, latest).
#
# The images also built for arm64 (MULTIARCH, the arm64 list in images.yaml) are pushed by
# digest only, without a tag: publish-index.sh then tags one multi-arch index of their amd64
# and arm64 images, so receiver:latest is the Receiver for either platform.
#
# Writes each image it publishes to reports/published.sha256 ("<digest hex>  <image>", the
# shasum format), from which the release job attests where the images came from, and the
# untagged ones as <target>@<digest> to the step output "untagged" and to reports/untagged.
#   publish-images.sh SUFFIX TARGET...
# Logs in to ghcr.io as GHCR_USER with GHCR_TOKEN (kept in REGISTRY_AUTH_FILE). Needs skopeo,
# installed when the runner lacks it.
set -euo pipefail
suffix=$1
shift
read -ra multiarch <<< "${MULTIARCH:-}"

mapfile -t tags < <("$(dirname "$0")/release-tags.sh")
[ "${#tags[@]}" -gt 0 ] || exit 1

command -v skopeo > /dev/null || { sudo apt-get update -q && sudo apt-get install -y -q skopeo; }
skopeo login ghcr.io --username "${GHCR_USER:?}" --password-stdin <<< "${GHCR_TOKEN:?}"

dest=ghcr.io/${GITHUB_REPOSITORY,,}
mkdir -p reports
: > reports/published.sha256
: > reports/untagged
for t in "$@"; do
  src=docker://localhost:5000/$t$suffix:ci
  digest=$(skopeo inspect --tls-verify=false --format '{{.Digest}}' "$src")
  if [[ " ${multiarch[*]} " == *" $t "* ]]; then
    skopeo copy --quiet --src-tls-verify=false --preserve-digests --retry-times 3 \
      "$src" "docker://$dest/$t@$digest"
    echo "$t@$digest" >> reports/untagged
    echo "published $t$suffix $digest by digest, for its multi-arch index"
  else
    for tag in "${tags[@]}"; do
      skopeo copy --quiet --src-tls-verify=false --preserve-digests --retry-times 3 \
        "$src" "docker://$dest/$t:$tag"
      echo "- \`$dest/$t:$tag\` ($digest)" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
    done
    echo "published $t $digest as ${tags[*]}"
  fi
  echo "${digest#sha256:}  $dest/$t" >> reports/published.sha256
done
echo "untagged=$(paste -sd' ' reports/untagged)" >> "${GITHUB_OUTPUT:-/dev/stdout}"
