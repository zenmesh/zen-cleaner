#!/usr/bin/env python3
# Copyright 2026 Zen Mesh
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
"""Render the krew plugin manifest from the template + the built archives.

Usage:
  render-krew-manifest.py <version> <artifacts-dir> <template> <dest>

The version pins the URIs; every platform block's sha256 is computed from
the archive file in artifacts-dir (zen-cleaner-<version>-<os>-<arch>.tar.gz).
The manifest parses (yaml.safe_load) before it is written — a malformed
manifest must never become a release asset.
"""

import hashlib
import pathlib
import sys

import yaml

PLATFORMS = [
    ("linux", "amd64"), ("linux", "arm64"),
    ("darwin", "amd64"), ("darwin", "arm64"),
    ("windows", "amd64"), ("windows", "arm64"),
]


def main() -> int:
    version, outdir, tmpl, dest = sys.argv[1], pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]), sys.argv[4]
    text = tmpl.read_text()

    sha = {}
    for p in outdir.glob("zen-cleaner-*.tar.gz"):
        sha[p.name] = hashlib.sha256(p.read_bytes()).hexdigest()

    blocks = []
    for osname, arch in PLATFORMS:
        name = f"zen-cleaner-{version}-{osname}-{arch}.tar.gz"
        if name not in sha:
            raise SystemExit(f"missing archive for {osname}/{arch}: {name}")
        binname = "kubectl-zen_cleaner.exe" if osname == "windows" else "kubectl-zen_cleaner"
        blocks.append(
            f"  - selector:\n"
            f"      matchLabels:\n"
            f"        os: {osname}\n"
            f"        arch: {arch}\n"
            f"    uri: https://github.com/zenmesh/zen-cleaner/releases/download/{version}/{name}\n"
            f"    sha256: {sha[name]}\n"
            f"    bin: {binname}\n"
            f"    files:\n"
            f"    - from: \"*\"\n"
            f"      to: \".\""
        )

    out = text.replace("{{ version }}", version).replace("{{ platforms }}", "\n".join(blocks))
    parsed = yaml.safe_load(out)  # parse-guard before it becomes an asset
    if parsed["spec"]["version"] != f"v{version}":
        raise SystemExit("manifest version drift")
    pathlib.Path(dest).write_text(out)
    print(f"krew manifest rendered: {dest} ({len(PLATFORMS)} platforms)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
