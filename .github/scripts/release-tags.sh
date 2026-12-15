#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Prints the tags a release publishes each image under, one per line, for the tag being built
# (GITHUB_REF_NAME, a vMAJOR.MINOR.PATCH[-pre] tag):
#   MAJOR.MINOR.PATCH[-pre]  sha-<7 hex>  and, when not a pre-release, MAJOR.MINOR and latest
# Fails on any other ref, so nothing is published from it.
#   release-tags.sh
set -euo pipefail

ref=${GITHUB_REF_NAME:?}
if ! [[ "$ref" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "::error::Release tags are vMAJOR.MINOR.PATCH (v1.2.0, v1.3.0-rc.1); $ref is not one, so nothing is published" >&2
  exit 1
fi
echo "${ref#v}"
echo "sha-${GITHUB_SHA::7}"
[ -n "${BASH_REMATCH[4]}" ] || printf '%s\n' "${BASH_REMATCH[1]}.${BASH_REMATCH[2]}" latest
