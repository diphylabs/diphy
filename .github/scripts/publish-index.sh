#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Publishes the multi-arch images of a release: for each image built for both platforms, one
# OCI index of the amd64 and arm64 images publish-images.sh pushed by digest, tagged as
# release-tags.sh lists (receiver:1.2.0, receiver:latest ...). Docker pulls the platform it
# needs from it. The images themselves are not copied again: the index names them by digest.
#
# Adds each index to reports/published.sha256, so the release job attests it as well as the
# two images in it.
#   publish-index.sh "AMD64 TARGET@DIGEST..." "ARM64 TARGET@DIGEST..."
# Logs in to ghcr.io as GHCR_USER with GHCR_TOKEN. Needs docker buildx (imagetools).
set -euo pipefail
read -ra amd64 <<< "${1:-}"
read -ra arm64 <<< "${2:-}"
[ "${#arm64[@]}" -gt 0 ] || { echo "::error::No arm64 image was published, so there is no index to make"; exit 1; }

mapfile -t tags < <("$(dirname "$0")/release-tags.sh")
[ "${#tags[@]}" -gt 0 ] || exit 1

docker login ghcr.io --username "${GHCR_USER:?}" --password-stdin <<< "${GHCR_TOKEN:?}"

dest=ghcr.io/${GITHUB_REPOSITORY,,}
source=${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY:?}
mkdir -p reports
for a in "${arm64[@]}"; do
  t=${a%@*} arm=${a#*@} amd=""
  for b in "${amd64[@]+"${amd64[@]}"}"; do [ "${b%@*}" = "$t" ] && amd=${b#*@}; done
  [ -n "$amd" ] || { echo "::error::$t was published for arm64 but not for amd64"; exit 1; }

  args=()
  for tag in "${tags[@]}"; do args+=(--tag "$dest/$t:$tag"); done
  docker buildx imagetools create "${args[@]}" \
    --annotation "index:org.opencontainers.image.title=$t" \
    --annotation "index:org.opencontainers.image.source=$source" \
    --annotation "index:org.opencontainers.image.revision=${GITHUB_SHA:-}" \
    --annotation "index:org.opencontainers.image.version=${tags[0]}" \
    --annotation "index:org.opencontainers.image.licenses=AGPL-3.0-or-later" \
    "$dest/$t@$amd" "$dest/$t@$arm"

  # The index's digest is the SHA-256 of its bytes as the registry serves them.
  digest=sha256:$(docker buildx imagetools inspect --raw "$dest/$t:${tags[0]}" | sha256sum | cut -d' ' -f1)
  for tag in "${tags[@]}"; do
    echo "- \`$dest/$t:$tag\` ($digest: linux/amd64 $amd, linux/arm64 $arm)" >> "${GITHUB_STEP_SUMMARY:-/dev/stdout}"
  done
  echo "${digest#sha256:}  $dest/$t" >> reports/published.sha256
  echo "published $t $digest (amd64 $amd, arm64 $arm) as ${tags[*]}"
done
