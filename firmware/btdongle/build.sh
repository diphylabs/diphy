#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# Builds the Bluetooth dongle firmware (Zephyr hci_usb for the nRF52840 Dongle) in
# Docker, into ./out: hci_usb.hex, and hci_usb.zip for the dongle's USB bootloader.
#   firmware/btdongle/build.sh
# Needs internet the first time (Zephyr and its toolchain, about 1 GB, kept in a volume).
set -eu
cd "$(dirname "$0")"
mkdir -p out
ZEPHYR=v4.4.2 SDK=1.0.1
docker run --rm -v "$PWD":/work -v diphy-zephyr:/z -e ZEPHYR=$ZEPHYR -e SDK=$SDK python:3.13-slim sh -euc '
  apt-get update -qq && apt-get install -y -qq --no-install-recommends git cmake ninja-build device-tree-compiler xz-utils wget file >/dev/null
  ARCH=$(uname -m)
  if [ ! -d /z/sdk/zephyr-sdk-$SDK ]; then
    mkdir -p /z/sdk && cd /z/sdk
    wget -q https://github.com/zephyrproject-rtos/sdk-ng/releases/download/v$SDK/zephyr-sdk-${SDK}_linux-${ARCH}_minimal.tar.xz
    tar xf zephyr-sdk-${SDK}_linux-${ARCH}_minimal.tar.xz && rm zephyr-sdk-*.tar.xz
    cd zephyr-sdk-$SDK
    wget -q https://github.com/zephyrproject-rtos/sdk-ng/releases/download/v$SDK/toolchain_gnu_linux-${ARCH}_arm-zephyr-eabi.tar.xz
    mkdir -p gnu && tar xf toolchain_gnu_linux-${ARCH}_arm-zephyr-eabi.tar.xz -C gnu && rm toolchain_*.tar.xz
  fi
  /z/sdk/zephyr-sdk-$SDK/setup.sh -c >/dev/null
  pip install -q west
  if [ ! -d /z/ws/zephyr ]; then
    west init -m https://github.com/zephyrproject-rtos/zephyr --mr $ZEPHYR /z/ws
    cd /z/ws && west config manifest.project-filter -- "-.*,+hal_nordic,+cmsis_6"
    west update --narrow -o=--depth=1
  fi
  cd /z/ws && pip install -q -r zephyr/scripts/requirements-base.txt
  west build -p always -b nrf52840dongle/nrf52840 zephyr/samples/bluetooth/hci_usb -d /tmp/build -- -DEXTRA_CONF_FILE=/work/overlay.conf
  cp /tmp/build/zephyr/zephyr.hex /work/out/hci_usb.hex
  grep -E "CONFIG_BT_CTLR_DATA_LENGTH_MAX|CONFIG_BT_CTLR_TX_PWR_PLUS_8|CONFIG_BT_CTLR_PHY_2M=" /tmp/build/zephyr/.config
'
echo "built: $(ls -la out/hci_usb.hex)"
