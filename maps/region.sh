#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Makes a regional extract of Protomaps' daily OpenStreetMap build in this folder, for
# street detail on the maps (docs/tools.md, Maps). Run it on a computer with internet and Docker,
# then copy the file to the station's maps folder: the maps pick it up when they next load.
#
#   maps/region.sh benelux 2.5,49.4,7.3,53.6        west,south,east,north in degrees
#   maps/region.sh benelux 2.5,49.4,7.3,53.6 13     a lower maximum zoom: a smaller file
set -eu
name=${1:?usage: maps/region.sh name west,south,east,north [maxzoom]}
bbox=${2:?usage: maps/region.sh name west,south,east,north [maxzoom]}
maxzoom=${3:-15}
dir=$(cd "$(dirname "$0")" && pwd)
build=$(curl -fsS https://build-metadata.protomaps.dev/builds.json | grep -o '[0-9]\{8\}\.pmtiles' | sort | tail -1)
echo "extracting $name ($bbox, to zoom $maxzoom) from $build"
docker run --rm -v "$dir:/maps" protomaps/go-pmtiles:v1.31.2 \
    extract "https://build.protomaps.com/$build" "/maps/$name.pmtiles" --bbox="$bbox" --maxzoom="$maxzoom"
ls -lh "$dir/$name.pmtiles"
