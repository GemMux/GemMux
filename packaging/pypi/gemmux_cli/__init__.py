"""Thin uvx/pip binary launcher for GemMux with SHA-256 verification."""

from __future__ import annotations

import hashlib
import os
import platform
import stat
import subprocess
import sys
import tarfile
import urllib.request
import zipfile
from pathlib import Path

VERSION = os.environ.get("GEMMUX_VERSION", "0.4.0")
REPO = "GemMux/GemMux"


def _platform_spec() -> tuple[str, str, str, str]:
    sys_name = platform.system().lower()
    machine = platform.machine().lower()
    goos = {"darwin": "darwin", "linux": "linux", "windows": "windows"}.get(sys_name)
    goarch = {"x86_64": "amd64", "amd64": "amd64", "arm64": "arm64", "aarch64": "arm64"}.get(machine)
    if not goos or not goarch:
        raise RuntimeError(f"Unsupported platform: {sys_name}/{machine}")
    ext = "zip" if goos == "windows" else "tar.gz"
    bin_name = "gemmux.exe" if goos == "windows" else "gemmux"
    return goos, goarch, ext, bin_name


def _ensure_binary() -> Path:
    goos, goarch, ext, bin_name = _platform_spec()
    cache_dir = Path.home() / ".cache" / "gemmux" / f"v{VERSION}"
    bin_path = cache_dir / bin_name
    if bin_path.exists():
        return bin_path

    cache_dir.mkdir(parents=True, exist_ok=True)
    archive_name = f"gemmux_{VERSION}_{goos}_{goarch}.{ext}"
    base = f"https://github.com/{REPO}/releases/download/v{VERSION}"
    archive_path = cache_dir / archive_name

    print(f"[gemmux] Downloading v{VERSION} ({goos}/{goarch})...", file=sys.stderr)
    urllib.request.urlretrieve(f"{base}/{archive_name}", archive_path)
    sums_text = urllib.request.urlopen(f"{base}/checksums.txt").read().decode("utf-8")

    expected = None
    for line in sums_text.splitlines():
        parts = line.strip().split()
        if len(parts) == 2 and parts[1] == archive_name:
            expected = parts[0]
            break
    if not expected:
        raise RuntimeError(f"SHA-256 entry missing for {archive_name}")

    actual = hashlib.sha256(archive_path.read_bytes()).hexdigest()
    if actual != expected:
        archive_path.unlink(missing_ok=True)
        raise RuntimeError(f"SHA-256 mismatch for {archive_name}")

    if ext == "tar.gz":
        with tarfile.open(archive_path, "r:gz") as tf:
            tf.extract(bin_name, path=cache_dir)
    else:
        with zipfile.ZipFile(archive_path, "r") as zf:
            zf.extract(bin_name, path=cache_dir)

    archive_path.unlink(missing_ok=True)
    bin_path.chmod(bin_path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
    return bin_path


def main() -> None:
    try:
        bin_path = _ensure_binary()
        res = subprocess.run([str(bin_path), *sys.argv[1:]], check=False)
        sys.exit(res.returncode)
    except Exception as exc:
        print(f"[gemmux] {exc}", file=sys.stderr)
        sys.exit(1)
