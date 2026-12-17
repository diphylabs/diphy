#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Writes the buildx bake definition (JSON) that builds the given images for one platform in a
# single build, so the stages they share (Debian runtime, SoapySDR, Go modules, the Go
# binaries) are built once. Each image is pushed to the job's own registry as
#   localhost:5000/<target><suffix>:ci
# where it is scanned, and copied to ghcr.io from there on a release (publish-images.sh).
# With OUTPUT=cacheonly the images are only built into the build cache, not pushed anywhere
# (the push to main, which keeps the cache like main for the pull requests after it).
#   bake-file.sh PLATFORM SUFFIX TARGET... > bake.json
#
# Build cache: each image keeps its own cache on ghcr.io, ghcr.io/<owner>/<repo>/cache:<target><suffix>
# (one cache shared by several targets would keep only the last target's). Every run reads it,
# whatever the branch or tag; only runs with CACHE_WRITE=true (a push to main, the weekly and
# manual runs) write it.
# GitHub's own Actions cache does not do here: a pull request cannot read what a tag or another
# branch saved, and one full build fills most of its 10 GB.
#
# The dates passed to the Dockerfile (BASE_DATE and the others) make it fetch again what changes
# outside the repository: Alpine and Debian updates, the map, the satellites' orbital elements, the
# aircraft data. A release fetches them on its day. Other runs use the ISO week (2026-W51), so the
# weekly run's cache serves the pull requests of the whole week.
set -euo pipefail
platform=$1 suffix=$2
shift 2
[ "$#" -gt 0 ] || { echo "bake-file.sh: no target" >&2; exit 1; }

case "${GITHUB_REF:-}" in
  refs/tags/v*) day=$(date -u +%F) ;;
  *) day=$(date -u +%G-W%V) ;;
esac
cache=$(tr '[:upper:]' '[:lower:]' <<< "ghcr.io/${GITHUB_REPOSITORY:-diphylabs/diphy}/cache")
cache_write=${CACHE_WRITE:-false}
cacheonly=false
case "${OUTPUT:-registry}" in
  registry) ;;
  cacheonly) cacheonly=true; [ "$cache_write" = true ] || { echo "bake-file.sh: OUTPUT=cacheonly needs CACHE_WRITE=true" >&2; exit 1; } ;;
  *) echo "bake-file.sh: OUTPUT is registry or cacheonly, not $OUTPUT" >&2; exit 1 ;;
esac
# What the diphy and observatory binaries report as their version.
case "${GITHUB_REF:-}" in
  refs/tags/v*) version=${GITHUB_REF#refs/tags/v} ;;
  refs/pull/*) version=pr-$(cut -d/ -f3 <<< "$GITHUB_REF") ;;
  refs/heads/*) version=${GITHUB_REF#refs/heads/} ;;
  *) version=dev ;;
esac
repo=${GITHUB_REPOSITORY:-diphylabs/diphy}

jq -n \
  --arg platform "$platform" --arg suffix "$suffix" --arg day "$day" --arg version "$version" \
  --arg source "${GITHUB_SERVER_URL:-https://github.com}/$repo" --arg revision "${GITHUB_SHA:-}" \
  --arg created "$(date -u +%FT%TZ)" --arg cache "$cache" --argjson cache_write "$cache_write" \
  --argjson cacheonly "$cacheonly" \
  '$ARGS.positional as $targets | {
    group: {default: {targets: $targets}},
    target: (reduce $targets[] as $t ({}; .[$t] = {
      context: ".",
      dockerfile: "Dockerfile",
      target: $t,
      platforms: [$platform],
      args: {
        VERSION: $version,
        BASE_DATE: $day,
        MAP_DATE: $day,
        ELEMENTS_DATE: $day,
        AIRCRAFT_DATA_DATE: $day
      },
      labels: {
        "org.opencontainers.image.title": $t,
        "org.opencontainers.image.source": $source,
        "org.opencontainers.image.revision": $revision,
        "org.opencontainers.image.version": $version,
        "org.opencontainers.image.created": $created,
        "org.opencontainers.image.licenses": "AGPL-3.0-or-later"
      },
      tags: (if $cacheonly then [] else ["localhost:5000/\($t)\($suffix):ci"] end),
      "cache-from": ["type=registry,ref=\($cache):\($t)\($suffix)"],
      "cache-to": (if $cache_write
        then ["type=registry,ref=\($cache):\($t)\($suffix),mode=max,image-manifest=true,oci-mediatypes=true,ignore-error=true"]
        else [] end),
      output: (if $cacheonly then ["type=cacheonly"] else ["type=registry,registry.insecure=true"] end)
    }))
  }' --args "$@"
