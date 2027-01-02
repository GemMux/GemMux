"""Thin uvx/pip binary launcher for GemMux with SHA-256 verification."""

from __future__ import annotations

import hashlib
import os
import platform
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import urllib.request
import zipfile
from pathlib import Path

SEMVER_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$")
VERSION = os.environ.get("GEMMUX_VERSION", "0.4.1").strip()
REPO = "GemMux/GemMux"


def _platform_spec() -> tuple[str, str, str, str]:
    if not SEMVER_RE.match(VERSION):
        raise RuntimeError(f"Invalid GEMMUX_VERSION: {VERSION!r}")
    sys_name = platform.system().lower()
    machine = platform.machine().lower()
    goos = {"darwin": "darwin", "linux": "linux", "windows": "windows"}.get(sys_name)
    goarch = {"x86_64": "amd64", "amd64": "amd64", "arm64": "arm64", "aarch64": "arm64"}.get(machine)
    if not goos or not goarch:
        raise RuntimeError(f"Unsupported platform: {sys_name}/{machine}")
    ext = "zip" if goos == "windows" else "tar.gz"
    bin_name = "gemmux.exe" if goos == "windows" else "gemmux"
    return goos, goarch, ext, bin_name


def _extract_single_binary(archive_path: Path, ext: str, bin_name: str, dest: Path) -> None:
    """Safely extract only the exact binary member as a regular file (no path traversal or symlinks)."""
    tmp_dest = dest.with_suffix(dest.suffix + ".tmp")
    if ext == "tar.gz":
        with tarfile.open(archive_path, "r:gz") as tf:
            member = None
            for m in tf.getmembers():
                clean = m.name.lstrip("./")
                if clean == bin_name and m.isfile():
                    member = m
                    break
            if member is None:
                raise RuntimeError(f"Binary {bin_name!r} not found as regular file in archive")
            src = tf.extractfile(member)
            if src is None:
                raise RuntimeError(f"Could not read {bin_name!r} from archive")
            with src, open(tmp_dest, "wb") as out:
                shutil.copyfileobj(src, out)
    else:
        with zipfile.ZipFile(archive_path, "r") as zf:
            match = None
            for info in zf.infolist():
                clean = info.filename.lstrip("./")
                if clean == bin_name and not info.is_dir():
                    match = info
                    break
            if match is None:
                raise RuntimeError(f"Binary {bin_name!r} not found in archive")
            with zf.open(match, "r") as src, open(tmp_dest, "wb") as out:
                shutil.copyfileobj(src, out)
    os.replace(tmp_dest, dest)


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
    with urllib.request.urlopen(f"{base}/checksums.txt", timeout=30) as resp:
        sums_text = resp.read().decode("utf-8")

    expected = None
    for line in sums_text.splitlines():
        parts = line.strip().split()
        if len(parts) == 2 and parts[1] == archive_name:
            expected = parts[0].lower()
            break
    if not expected:
        raise RuntimeError(f"SHA-256 entry missing for {archive_name}")

    actual = hashlib.sha256(archive_path.read_bytes()).hexdigest().lower()
    if actual != expected:
        archive_path.unlink(missing_ok=True)
        raise RuntimeError(f"SHA-256 mismatch for {archive_name}")

    _extract_single_binary(archive_path, ext, bin_name, bin_path)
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
