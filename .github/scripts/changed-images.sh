#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Picks the images to build and scan from .github/images.yaml:
#   pull request              the images whose files the pull request changes, leaving out
#                             changes to code alone (the paths under code); a change to a path
#                             under always builds every image. A change to a path under rescan
#                             (the scan rules) scans again the published images it does not build
#   push to main              the images whose files the push changes, code included, to
#                             build into the cache only (every image when the range is unknown)
#   v* tag, schedule, manual  every image
#   anything else             none
# Writes to $GITHUB_OUTPUT:
#   amd64  the images to build for linux/amd64, space-separated
#   arm64  the images to build for linux/arm64: the same ones
#   any    true when amd64 is not empty
#   rescan the published images to scan again (both platforms), space-separated
# Also fails if a COPY source in the Dockerfile belongs to no image and is not unpublished.
# Needs yq (v4), jq and the full git history.
set -euo pipefail

cfg=.github/images.yaml
out=${GITHUB_OUTPUT:-/dev/stdout}

# A file matches a path when it is that file, or lies under it when the path ends in /.
matches() { [ "$1" = "$2" ] || { [[ "$2" == */ ]] && [[ "$1" == "$2"* ]]; }; }
# A file matches one of the paths after the first argument.
matches_any() {
  local f=$1 p; shift
  for p in "$@"; do matches "$f" "$p" && return 0; done
  return 1
}

# The paths of one image, groups expanded.
paths_of() {
  local p
  while read -r p; do
    [ -n "$p" ] || continue
    if [[ "$p" == @* ]]; then
      yq -r ".groups[\"${p#@}\"][]" "$cfg"
    else
      echo "$p"
    fi
  done < <(yq -r ".images[\"$1\"][]" "$cfg")
}

mapfile -t images < <(yq -r '.images | keys | .[]' "$cfg")
mapfile -t always < <(yq -r '.always[]' "$cfg")
mapfile -t code < <(yq -r '.code // [] | .[]' "$cfg")
mapfile -t rescan_paths < <(yq -r '.rescan // [] | .[]' "$cfg")

# ---- every COPY source in the Dockerfile must belong to an image or be unpublished
mapfile -t known < <({ for i in "${images[@]}"; do paths_of "$i"; done; yq -r '.always[], .unpublished[]' "$cfg"; } | sort -u)
missing=0
while read -r src; do
  covered=0
  for k in "${known[@]}"; do
    # overlap either way: COPY cmd/ is covered by cmd/diphy/, COPY tools/x/web/ by tools/x/
    if matches "$src" "$k" || matches "$k" "$src"; then covered=1; break; fi
  done
  if [ "$covered" = 0 ]; then
    echo "::error file=$cfg::The Dockerfile copies $src, which belongs to no image in $cfg (and is not under unpublished)"
    missing=1
  fi
done < <(grep -E '^(COPY|ADD) ' Dockerfile | grep -v -- '--from=' | grep -vE 'https?://' \
          | sed -E 's/^(COPY|ADD) +//; s/--[a-z]+=[^ ]+ +//g' | awk '{for (i = 1; i < NF; i++) print $i}' | sort -u)
[ "$missing" = 0 ] || exit 1

# ---- which images
selected=() rescan=()
case "${EVENT:-}:${GITHUB_REF:-}" in
  pull_request:*)
    mapfile -t changed < <(git diff --name-only "$PR_BASE...$PR_HEAD")
    echo "Changed files (${#changed[@]}), $PR_BASE...$PR_HEAD:"
    printf '  %s\n' "${changed[@]}"
    rebuild_all=0 rescan_all=0 considered=()
    for f in "${changed[@]}"; do
      if matches_any "$f" "${always[@]}"; then
        echo "$f is used by every image"; rebuild_all=1; break
      fi
      # the scan rules: no image changes, the published ones are scanned again below
      if [ "${#rescan_paths[@]}" -gt 0 ] && matches_any "$f" "${rescan_paths[@]}"; then
        echo "$f changes how images are scanned"; rescan_all=1; continue
      fi
      # code alone is compiled, tested and scanned without building the images
      matches_any "$f" "${code[@]}" || considered+=("$f")
    done
    if [ "$rebuild_all" = 1 ]; then
      selected=("${images[@]}")
    elif [ "${#considered[@]}" -gt 0 ]; then
      for i in "${images[@]}"; do
        mapfile -t ps < <(paths_of "$i")
        for f in "${considered[@]}"; do
          if matches_any "$f" "${ps[@]}"; then selected+=("$i"); break; fi
        done
      done
    fi
    if [ "$rescan_all" = 1 ]; then
      for i in "${images[@]}"; do
        [[ " ${selected[*]+"${selected[*]}"} " == *" $i "* ]] || rescan+=("$i")
      done
    fi ;;
  push:refs/heads/main)
    # Builds only to keep the layer cache like main, for the pull requests after it: code counts.
    # PUSH_BEFORE is all zeros when the branch is new
    if [ -n "${PUSH_BEFORE:-}" ] && [ -n "${PUSH_BEFORE//0/}" ] && git cat-file -e "${PUSH_BEFORE}^{commit}" 2>/dev/null; then
      mapfile -t changed < <(git diff --name-only "$PUSH_BEFORE" "${GITHUB_SHA:?}")
      echo "Changed files (${#changed[@]}), $PUSH_BEFORE..$GITHUB_SHA:"
      printf '  %s\n' "${changed[@]}"
      rebuild_all=0
      for f in "${changed[@]}"; do
        if matches_any "$f" "${always[@]}"; then
          echo "$f is used by every image"; rebuild_all=1; break
        fi
      done
      if [ "$rebuild_all" = 1 ]; then
        selected=("${images[@]}")
      else
        for i in "${images[@]}"; do
          mapfile -t ps < <(paths_of "$i")
          for f in "${changed[@]}"; do
            if matches_any "$f" "${ps[@]}"; then selected+=("$i"); break; fi
          done
        done
      fi
    else
      echo "push to main: the commits before are unknown, every image"
      selected=("${images[@]}")
    fi ;;
  push:refs/tags/v*|schedule:*|workflow_dispatch:*)
    echo "${EVENT} ${GITHUB_REF:-}: every image"
    selected=("${images[@]}") ;;
  *)
    echo "${EVENT:-no event} ${GITHUB_REF:-}: no image" ;;
esac

arm64=("${selected[@]+"${selected[@]}"}")

if [ "${#selected[@]}" -eq 0 ]; then
  echo "No image to build"
  echo "any=false" >> "$out"
else
  echo "Images to build: ${selected[*]} (arm64: ${arm64[*]:-none})"
  echo "any=true" >> "$out"
fi
echo "amd64=${selected[*]+"${selected[*]}"}" >> "$out"
echo "arm64=${arm64[*]+"${arm64[*]}"}" >> "$out"
[ "${#rescan[@]}" -eq 0 ] || echo "Published images to scan again: ${rescan[*]}"
echo "rescan=${rescan[*]+"${rescan[*]}"}" >> "$out"
