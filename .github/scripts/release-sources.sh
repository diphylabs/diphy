#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Attaches to the GitHub release of a v* tag the source of every GPL and AGPL program its images
# hold, at the very ref the Dockerfile builds (THIRD_PARTY_NOTICES.md), with SoapyRemote and Labs'
# patch to it. Makes the release, with notes generated from the pull requests, if there is none
# (a pre-release for a tag such as v1.3.0-rc.1).
#
#   release-sources.sh v0.2.0        (GH_TOKEN with contents: write, run from the repository root)
set -euo pipefail

tag=${1:?usage: release-sources.sh TAG}

# The value an ARG has in the Dockerfile: arg NAME
arg() {
	local v
	v=$(grep -E "^ARG (.* )?$1=" Dockerfile | head -1 | sed -E "s/^ARG (.* )?$1=([^ ]+).*/\2/")
	[[ -n $v ]] || { echo "no ARG $1 in the Dockerfile" >&2; exit 1; }
	echo "$v"
}
# The tag of the image a stage is built FROM: from_tag IMAGE
from_tag() {
	local v
	v=$(grep -E "^FROM $1:" Dockerfile | head -1 | sed -E "s|^FROM $1:([^ ]+).*|\1|")
	[[ -n $v ]] || { echo "no FROM $1 in the Dockerfile" >&2; exit 1; }
	echo "$v"
}

# name  GitHub repository  ref
sources=(
	"rtl-sdr-blog rtlsdrblog/rtl-sdr-blog $(arg RTLSDR_REF)"
	"dump1090-fa flightaware/dump1090 $(arg DUMP1090_REF)"
	"AIS-catcher jvde-github/AIS-catcher $(arg AISCATCHER_REF)"
	"rtl_433 merbanan/rtl_433 $(arg RTL433_REF)"
	"SoapyRemote pothosware/SoapyRemote $(arg SOAPYREMOTE_REF)"
	"openwebrx luarvique/openwebrx $(from_tag slechev/openwebrxplus)"
)

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
for s in "${sources[@]}"; do
	read -r name repo ref <<< "$s"
	file="$out/source-$name-$ref.tar.gz"
	echo "source: $name at $ref"
	curl -fsSL --retry 3 -o "$file" "https://github.com/$repo/archive/$ref.tar.gz"
done
cp radios/soapyremote-client-gone.patch "$out/source-SoapyRemote-diphy.patch"

# A pre-release tag (v1.3.0-rc.1) makes a pre-release, which never becomes the Latest release.
pre=()
[[ $tag == *-* ]] && pre=(--prerelease)
# Named as every release is: "Diphy Labs 1.2.0" for v1.2.0.
gh release view "$tag" > /dev/null 2>&1 \
  || gh release create "$tag" --verify-tag --title "Diphy Labs ${tag#v}" --generate-notes "${pre[@]}"
gh release upload "$tag" --clobber "$out"/*
