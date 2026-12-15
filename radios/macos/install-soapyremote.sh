#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Builds SoapySDRServer for macOS with the Diphy fix (radios/soapyremote-client-gone.patch:
# without it, a tool that crashes mid-stream leaves the server stuck for every client),
# and installs the RTL-SDR and HackRF SoapySDR modules with Homebrew.
#
#   radios/macos/install-soapyremote.sh            # builds into ~/.diphy/soapy
#   ~/.diphy/soapy/bin/SoapySDRServer --bind=0.0.0.0:55132
#
# Environment: PREFIX (install directory), SOAPYREMOTE_REF (git tag), SKIP_BREW=1.
set -eu
PREFIX="${PREFIX:-$HOME/.diphy/soapy}"
REF="${SOAPYREMOTE_REF:-soapy-remote-0.5.3}"
HERE=$(cd "$(dirname "$0")/.." && pwd)

if [ "${SKIP_BREW:-0}" != 1 ]; then
  brew install soapysdr soapyrtlsdr soapyhackrf cmake
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git clone --quiet --depth 1 --branch "$REF" https://github.com/pothosware/SoapyRemote "$work/src"
git -C "$work/src" apply "$HERE/soapyremote-client-gone.patch"
cmake -S "$work/src" -B "$work/build" -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$PREFIX" >/dev/null
cmake --build "$work/build" -j >/dev/null
cmake --install "$work/build" >/dev/null

echo
echo "Installed $PREFIX/bin/SoapySDRServer. Start it with:"
echo "  $PREFIX/bin/SoapySDRServer --bind=0.0.0.0:55132"
echo "Radios it can see:"
SoapySDRUtil --find 2>/dev/null | grep -E "driver|label|serial" || echo "  (none: plug in an RTL-SDR or HackRF)"
