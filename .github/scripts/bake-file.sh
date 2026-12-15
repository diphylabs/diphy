#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Writes the buildx bake definition (JSON) that builds the given images for one platform in a
# single build, so the stages they share (Debian runtime, SoapySDR, Go modules, the Go
# binaries) are built once. Each image is pushed to the job's own registry as
#   localhost:5000/<target><suffix>:ci
# where it is scanned, and copied to ghcr.io from there on a release (publish-images.sh).
#   bake-file.sh PLATFORM SUFFIX TARGET... > bake.json
# Each image keeps its own GitHub Actions cache scope (<target><suffix>): one scope shared by
# several targets would keep only the last target's cache.
set -euo pipefail
platform=$1 suffix=$2
shift 2
[ "$#" -gt 0 ] || { echo "bake-file.sh: no target" >&2; exit 1; }

day=$(date -u +%F)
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
  --arg created "$(date -u +%FT%TZ)" \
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
      tags: ["localhost:5000/\($t)\($suffix):ci"],
      "cache-from": ["type=gha,scope=\($t)\($suffix)"],
      "cache-to": ["type=gha,mode=max,ignore-error=true,scope=\($t)\($suffix)"],
      output: ["type=registry,registry.insecure=true"]
    }))
  }' --args "$@"
