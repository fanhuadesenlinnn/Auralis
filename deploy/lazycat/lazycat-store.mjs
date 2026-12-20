// Helper for LazyCat CLI image mirroring in CI/local builds.
// Credentials are supplied exclusively through environment variables / Secrets.
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { spawnSync } from 'node:child_process';

function resolveCliRoot() {
  const candidates = [
    process.env.LZC_CLI_ROOT,
    '.tools/node_modules/@lazycatcloud/lzc-cli',
    'deploy/lazycat/.tools/node_modules/@lazycatcloud/lzc-cli',
  ].filter(Boolean);
  for (const candidate of candidates) {
    const resolved = path.resolve(candidate);
    if (fs.existsSync(path.join(resolved, 'package.json'))) return resolved;
  }
  throw new Error('lzc-cli not found; install @lazycatcloud/lzc-cli@2.0.9 or set LZC_CLI_ROOT');
}

const cliRoot = resolveCliRoot();
const cli = path.join(cliRoot, 'scripts/cli.js');
const load = (file) => import(pathToFileURL(path.join(cliRoot, 'lib', file)).href);

function runCLI(args, capture = false) {
  const result = spawnSync(process.execPath, [cli, ...args], {
    env: process.env,
    encoding: 'utf8',
    timeout: 20 * 60 * 1000,
    maxBuffer: 4 * 1024 * 1024,
    stdio: capture ? ['ignore', 'pipe', 'pipe'] : ['ignore', 'inherit', 'inherit'],
  });
  if (result.error || result.status !== 0) {
    if (result.stderr) process.stderr.write(result.stderr);
    throw new Error(`LazyCat CLI failed: ${args[0]} ${args[1] || ''}`);
  }
  return result.stdout || '';
}

async function login() {
  const username = (process.env.LAZYCAT_USERNAME || '').trim();
  const password = (process.env.LAZYCAT_PASSWORD || '').trim();
  if (!username || !password) throw new Error('Missing LAZYCAT_USERNAME / LAZYCAT_PASSWORD');
  const { default: config } = await load('config/env.js');
  config.save = () => {};
  const { reLogin } = await load('appstore/login.js');
  await reLogin({ username, password });
  const token = String(config.get('token') || '').trim();
  if (!token || /[\r\n]/.test(token)) throw new Error('Login did not return a valid token');
  if (!process.env.GITHUB_ENV) {
    console.log('LazyCat login OK.');
    return;
  }
  console.log(`::add-mask::${token}`);
  fs.appendFileSync(process.env.GITHUB_ENV, `LZC_CLI_TOKEN=${token}\n`, { mode: 0o600 });
}

async function copyImage() {
  if (!process.env.LZC_CLI_TOKEN) throw new Error('Missing LZC_CLI_TOKEN');
  const image = process.env.PUBLIC_IMAGE || '';
  const arch = process.env.STORE_ARCH || 'amd64';
  if (!/^ghcr\.io\/[a-z0-9_./-]+:[a-z0-9_.-]+$/.test(image)) {
    throw new Error(`Invalid PUBLIC_IMAGE: ${image}`);
  }
  if (!['amd64', 'arm64'].includes(arch)) throw new Error(`Invalid STORE_ARCH: ${arch}`);

  const outDir = path.resolve(process.env.OUT_DIR || 'deploy/lazycat/dist');
  fs.mkdirSync(outDir, { recursive: true });

  const copied = runCLI(['appstore', 'copy-image', image, '--arch', arch, '--trace-level', 'quiet'], true);
  const refs = copied
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => /^registry\.lazycat\.cloud\/[A-Za-z0-9_./-]+:[A-Za-z0-9_.-]+$/.test(line));
  if (refs.length !== 1) {
    throw new Error(`copy-image did not return a unique LazyCat registry ref (got ${refs.length})`);
  }
  const ref = refs[0];

  fs.writeFileSync(path.join(outDir, `IMAGE-${arch}.txt`), `image: ${ref}\nsource: ${image}\narch: ${arch}\n`);
  fs.writeFileSync(
    path.join(outDir, `image-${arch}.json`),
    JSON.stringify({ source: image, image: ref, arch }, null, 2) + '\n',
  );
  if (process.env.GITHUB_OUTPUT) {
    fs.appendFileSync(process.env.GITHUB_OUTPUT, `lazycat_image=${ref}\n`);
  }
  console.log(`Copied (${arch}): ${image} -> ${ref}`);
}

try {
  const cmd = process.argv[2];
  if (cmd === 'login') await login();
  else if (cmd === 'copy-image') await copyImage();
  else throw new Error('Expected command: login | copy-image');
} catch (error) {
  let msg = String(error?.message || 'LazyCat operation failed');
  for (const s of [process.env.LAZYCAT_USERNAME, process.env.LAZYCAT_PASSWORD, process.env.LZC_CLI_TOKEN]) {
    if (s) msg = msg.split(s).join('***');
  }
  console.error(msg);
  process.exitCode = 1;
}
