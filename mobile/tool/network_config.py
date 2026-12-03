#!/usr/bin/env python3
"""Configure host networking and verify the settings in release artifacts."""

import argparse
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import xml.etree.ElementTree as ET


ANDROID = "{http://schemas.android.com/apk/res/android}"
INTERNET = "android.permission.INTERNET"


def configure_android(path):
    ET.register_namespace("android", ANDROID[1:-1])
    tree = ET.parse(path)
    root = tree.getroot()
    if not any(node.get(ANDROID + "name") == INTERNET for node in root.findall("uses-permission")):
        root.insert(0, ET.Element("uses-permission", {ANDROID + "name": INTERNET}))
    application = root.find("application")
    if application is None:
        raise ValueError("Android manifest has no application")
    application.set(ANDROID + "usesCleartextTraffic", "true")
    ET.indent(tree, space="    ")
    tree.write(path, encoding="utf-8", xml_declaration=True)


def verify_android(root):
    permissions = {node.get(ANDROID + "name") for node in root.findall("uses-permission")}
    if INTERNET not in permissions:
        raise ValueError("Release APK is missing android.permission.INTERNET")
    application = root.find("application")
    if application is None or application.get(ANDROID + "usesCleartextTraffic") != "true":
        raise ValueError("Release APK cannot connect to user-configured HTTP panels")


def configure_ios(path):
    with path.open("rb") as source:
        data = plistlib.load(source)
    data.setdefault("NSAppTransportSecurity", {})["NSAllowsArbitraryLoads"] = True
    data["NSLocalNetworkUsageDescription"] = (
        "S-UI Next needs local network access to connect to the panel address you enter."
    )
    with path.open("wb") as destination:
        plistlib.dump(data, destination)


def verify_ios(path):
    with path.open("rb") as source:
        data = plistlib.load(source)
    if not data.get("NSLocalNetworkUsageDescription", "").strip():
        raise ValueError("iPhone app is missing its local network usage description")
    if data.get("NSAppTransportSecurity", {}).get("NSAllowsArbitraryLoads") is not True:
        raise ValueError("iPhone app cannot connect to user-configured HTTP panels")


def _find_apkanalyzer():
    analyzer = shutil.which("apkanalyzer")
    if analyzer:
        return analyzer
    for variable in ("ANDROID_HOME", "ANDROID_SDK_ROOT"):
        sdk = os.environ.get(variable)
        if not sdk:
            continue
        sdk_path = Path(sdk)
        candidates = [
            sdk_path / "cmdline-tools" / "latest" / "bin" / "apkanalyzer",
            sdk_path / "cmdline-tools" / "latest" / "bin" / "apkanalyzer.bat",
            *sorted(sdk_path.glob("cmdline-tools/*/bin/apkanalyzer*"), reverse=True),
        ]
        for candidate in candidates:
            if candidate.is_file():
                return str(candidate)
    return None


def verify_apk(path):
    analyzer = _find_apkanalyzer()
    if not analyzer:
        raise RuntimeError("apkanalyzer is required to inspect the packaged Android manifest")
    completed = subprocess.run(
        [analyzer, "manifest", "print", str(path)],
        capture_output=True,
        text=True,
    )
    if completed.returncode != 0:
        detail = (completed.stderr or completed.stdout or "").strip()
        raise RuntimeError(f"apkanalyzer failed ({completed.returncode}): {detail}")
    verify_android(ET.fromstring(completed.stdout))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("configure-android", "configure-ios", "verify-apk", "verify-ios"))
    parser.add_argument("path", type=Path)
    args = parser.parse_args()
    actions = {
        "configure-android": configure_android,
        "configure-ios": configure_ios,
        "verify-apk": verify_apk,
        "verify-ios": verify_ios,
    }
    actions[args.action](args.path)
    print(f"{args.action}: OK")
