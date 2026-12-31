#!/usr/bin/env node
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const https = require('node:https');
const crypto = require('node:crypto');
const { spawnSync, execFileSync } = require('node:child_process');

const pkg = require('../package.json');
const SEMVER_RE = /^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$/;
const VERSION = (process.env.GEMMUX_VERSION || pkg.version || '').trim();
if (!SEMVER_RE.test(VERSION)) {
  console.error(`[gemmux] Invalid GEMMUX_VERSION: ${VERSION}`);
  process.exit(1);
}
const REPO = 'GemMux/GemMux';

function platformSpec() {
  const osMap = { darwin: 'darwin', linux: 'linux', win32: 'windows' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const goos = osMap[process.platform];
  const goarch = archMap[process.arch];
  if (!goos || !goarch) {
    throw new Error(`Unsupported platform: ${process.platform}/${process.arch}`);
  }
  const ext = goos === 'windows' ? 'zip' : 'tar.gz';
  const binName = goos === 'windows' ? 'gemmux.exe' : 'gemmux';
  return { goos, goarch, ext, binName, archive: `gemmux_${VERSION}_${goos}_${goarch}.${ext}` };
}

function download(url, dest) {
  return new Promise((resolve, reject) => {
    const get = (u, redirects = 0) => {
      if (redirects > 5) return reject(new Error('Too many redirects'));
      let parsed;
      try {
        parsed = new URL(u);
      } catch {
        return reject(new Error(`Invalid download URL: ${u}`));
      }
      if (parsed.protocol !== 'https:') {
        return reject(new Error(`Refusing non-HTTPS download URL: ${u}`));
      }
      https.get(u, { headers: { 'User-Agent': 'gemmux-npx-launcher' } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          const nextURL = new URL(res.headers.location, parsed).toString();
          return get(nextURL, redirects + 1);
        }
        if (res.statusCode !== 200) {
          return reject(new Error(`Download failed (${res.statusCode}): ${u}`));
        }
        const out = fs.createWriteStream(dest);
        res.pipe(out);
        out.on('finish', () => out.close(resolve));
        out.on('error', reject);
      }).on('error', reject);
    };
    get(url);
  });
}

async function ensureBinary() {
  const spec = platformSpec();
  const cacheDir = path.join(os.homedir(), '.cache', 'gemmux', `v${VERSION}`);
  const binPath = path.join(cacheDir, spec.binName);
  if (fs.existsSync(binPath)) return binPath;

  fs.mkdirSync(cacheDir, { recursive: true });
  const base = `https://github.com/${REPO}/releases/download/v${VERSION}`;
  const archivePath = path.join(cacheDir, spec.archive);
  const checksumPath = path.join(cacheDir, 'checksums.txt');

  console.error(`[gemmux] Downloading v${VERSION} (${spec.goos}/${spec.goarch})...`);
  await Promise.all([
    download(`${base}/${spec.archive}`, archivePath),
    download(`${base}/checksums.txt`, checksumPath),
  ]);

  // Verify SHA-256 checksum
  const sums = fs.readFileSync(checksumPath, 'utf8');
  const line = sums.split('\n').find((l) => {
    const parts = l.trim().split(/\s+/);
    return parts.length === 2 && parts[1] === spec.archive;
  });
  if (!line) throw new Error(`Checksum missing for ${spec.archive}`);
  const expectedHash = line.trim().split(/\s+/)[0].toLowerCase();
  const actualHash = crypto.createHash('sha256').update(fs.readFileSync(archivePath)).digest('hex').toLowerCase();
  if (actualHash !== expectedHash) {
    fs.unlinkSync(archivePath);
    throw new Error(`SHA-256 mismatch for ${spec.archive}`);
  }

  if (spec.ext === 'tar.gz') {
    execFileSync('tar', ['-xzf', archivePath, '-C', cacheDir, spec.binName]);
  } else {
    // Pass paths strictly via environment variables to avoid PowerShell string interpolation injection.
    execFileSync(
      'powershell',
      ['-NoProfile', '-Command', 'Expand-Archive -LiteralPath $env:GEMMUX_ARCHIVE -DestinationPath $env:GEMMUX_DEST -Force'],
      { env: { ...process.env, GEMMUX_ARCHIVE: archivePath, GEMMUX_DEST: cacheDir } }
    );
  }
  fs.unlinkSync(archivePath);
  fs.chmodSync(binPath, 0o755);
  return binPath;
}

(async () => {
  try {
    const bin = await ensureBinary();
    const res = spawnSync(bin, process.argv.slice(2), { stdio: 'inherit' });
    process.exit(res.status ?? 1);
  } catch (err) {
    console.error(`[gemmux] ${err.message}`);
    process.exit(1);
  }
})();
