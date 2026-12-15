#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# Runs Trivy in its pinned container with the repository mounted at /src and the gate policy
# (TRIVY_SEVERITY, TRIVY_IGNORE_UNFIXED, TRIVY_IGNOREFILE) passed through from the workflow.
# The Docker socket is mounted so `image` scans can read images in the local engine, and the
# host's network is used so they can read the job's registry at localhost:5000.
set -euo pipefail

cache="${HOME}/.cache/trivy"
mkdir -p "$cache"

exec docker run --rm --network host \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$PWD":/src -w /src \
  -v "$cache":/cache \
  -e TRIVY_CACHE_DIR=/cache \
  -e TRIVY_SEVERITY="${TRIVY_SEVERITY:-HIGH,CRITICAL}" \
  -e TRIVY_IGNORE_UNFIXED="${TRIVY_IGNORE_UNFIXED:-true}" \
  -e TRIVY_IGNOREFILE="${TRIVY_IGNOREFILE:-.security/trivy-ignore.yaml}" \
  -e TRIVY_DISABLE_TELEMETRY=true \
  "aquasec/trivy:${TRIVY_VERSION:-0.77.0}" "$@"
