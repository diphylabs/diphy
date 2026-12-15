# SPDX-License-Identifier: AGPL-3.0-or-later
# After each build, put the images a browser writes to the board in one folder, with
# where each goes: $RELAY_DIST/<env>/ (default .pio/build/<env>/parts), holding
# bootloader.bin, partitions.bin, boot_app0.bin, firmware.bin and manifest.json.
# The Relay serves them, and its page writes them over USB (Web Serial, esptool-js).
# Each part is written at its own offset, so the settings in NVS (Wi-Fi, link code) stay.
Import("env")  # noqa: F821 (PlatformIO)

import json
import os
import re
import shutil


def collect(source, target, env):
    out = os.environ.get("RELAY_DIST")
    out = os.path.join(out, env.subst("$PIOENV")) if out else env.subst("$BUILD_DIR/parts")
    os.makedirs(out, exist_ok=True)
    images = [(str(off), env.subst(path)) for off, path in env.get("FLASH_EXTRA_IMAGES", [])]
    images.append((env.subst("$ESP32_APP_OFFSET") or "0x10000", target[0].get_abspath()))
    parts = []
    for off, path in images:
        name = os.path.basename(path)
        if not os.path.isfile(path):
            raise SystemExit("relay: no " + path + " to collect")
        shutil.copyfile(path, os.path.join(out, name))
        parts.append({"file": name, "address": int(off, 0), "size": os.path.getsize(path)})
    with open(env.subst("$PROJECT_SRC_DIR/main.cpp")) as f:
        fw = re.search(r'FW = "([^"]+)"', f.read()).group(1)
    board = env.BoardConfig()
    manifest = {"env": env.subst("$PIOENV"), "board": board.get("name"), "chip": board.get("build.mcu"), "fw": fw, "parts": parts}
    with open(os.path.join(out, "manifest.json"), "w") as f:
        json.dump(manifest, f, indent=1)
    print("relay: firmware " + fw + " for " + manifest["board"] + " in " + out)


env.AddPostAction("$BUILD_DIR/${PROGNAME}.bin", collect)  # noqa: F821
