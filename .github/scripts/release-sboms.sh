#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Attaches to the GitHub release of a v* tag the CycloneDX SBOM of every image it published, as
# sbom-<target>.cdx.json and sbom-<target>-arm64.cdx.json. They are the SBOMs scan-images.sh
# wrote from the very images that were published (copied byte for byte after the scan), taken
# from the run's reports artifacts. Fails if an image has none. The image they describe is
# renamed from the job's registry (localhost:5000/<target><suffix>:ci) to the one published,
# ghcr.io/<owner>/<repo>/<target>:<version>; its digest is the same. For an image published for
# both platforms that tag is a multi-arch index: sbom-<target>.cdx.json describes its amd64
# image and sbom-<target>-arm64.cdx.json its arm64 one, each by its own digest.
#
#   release-sboms.sh TAG DIR "AMD64 TARGETS" "ARM64 TARGETS"
#     DIR  holds the downloaded artifacts: DIR/reports/images/<target>/sbom.cdx.json and
#          DIR/reports-arm64/images/<target>-arm64/sbom.cdx.json
# (GH_TOKEN with contents: write, GH_REPO; the release exists: release-sources.sh makes it)
# Needs jq.
set -euo pipefail

tag=${1:?usage: release-sboms.sh TAG DIR "AMD64 TARGETS" "ARM64 TARGETS"}
dir=${2:?}
read -ra amd64 <<< "${3:-}"
read -ra arm64 <<< "${4:-}"
repo=$(tr '[:upper:]' '[:lower:]' <<< "${GH_REPO:?}")
version=${tag#v}
[ "${#amd64[@]}" -gt 0 ] || { echo "::error::No image was built, so there is no SBOM to attach"; exit 1; }

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
missing=0
add() { # add ARTIFACT TARGET SUFFIX
  local src=$dir/$1/images/$2$3/sbom.cdx.json
  if [ -s "$src" ]; then
    jq --arg old "$2$3" --arg new "$2" --arg image "ghcr.io/$repo/$2" --arg tag "$version" '
      .metadata.component.name = "\($image):\($tag)"
      | .metadata.component.purl |= (sub("^pkg:oci/\($old)@"; "pkg:oci/\($new)@")
          | sub("repository_url=[^&]*"; "repository_url=\($image | @uri)"))
    ' "$src" > "$out/sbom-$2$3.cdx.json"
  else
    echo "::error::No SBOM for $2$3 ($src)"
    missing=1
  fi
}
for t in "${amd64[@]}"; do add reports "$t" ""; done
for t in "${arm64[@]+"${arm64[@]}"}"; do add reports-arm64 "$t" -arm64; done
[ "$missing" = 0 ] || exit 1

gh release upload "$tag" --clobber "$out"/*
echo "attached $(find "$out" -type f | wc -l | tr -d ' ') SBOMs to $tag"
