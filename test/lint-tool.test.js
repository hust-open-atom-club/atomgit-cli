const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { createHash } = require('node:crypto');

const root = path.resolve(__dirname, '..');
const version = fs.readFileSync(path.join(root, '.golangci-lint-version'), 'utf8').trim();
const unix = { skip: process.platform === 'win32' };

function script(file, body) {
  fs.writeFileSync(file, '#!/bin/sh\n' + body, { mode: 0o755 });
}

function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ag-lint-tool-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.mkdirSync(path.join(dir, 'bin'));
  fs.mkdirSync(path.join(dir, 'scripts'));
  fs.copyFileSync(path.join(root, '.golangci-lint-version'), path.join(dir, '.golangci-lint-version'));
  for (const name of ['check-golangci-lint.sh', 'install-golangci-lint.sh']) {
    fs.copyFileSync(path.join(root, 'scripts', name), path.join(dir, 'scripts', name));
  }
  return dir;
}

function run(command, args, dir, env = {}) {
  return spawnSync(command, args, {
    cwd: dir, encoding: 'utf8',
    env: { ...process.env, PATH: path.join(dir, 'bin') + path.delimiter + process.env.PATH, ...env },
  });
}

for (const scenario of ['expected', 'wrong', 'prerelease', 'malformed', 'failed', 'missing']) {
  test(`lint version preflight: ${scenario}`, unix, t => {
    const dir = fixture(t);
    const tool = path.join(dir, 'tool with spaces');
    if (scenario !== 'missing') {
      const value = { expected: version, wrong: '0.0.1', prerelease: `${version}-next`, malformed: `version ${version}`, failed: '' }[scenario];
      script(tool, `printf '%s\n' '${value}'\nexit ${scenario === 'failed' ? 1 : 0}\n`);
    }
    const result = run('sh', ['scripts/check-golangci-lint.sh', tool], dir);
    assert.equal(result.status, scenario === 'expected' ? 0 : 1, result.stderr);
  });
}

for (const failure of ['', 'version', 'format', 'fix', 'darwin']) {
  test(`full lint gate propagates ${failure || 'no'} failure`, unix, t => {
    const dir = fixture(t);
    fs.copyFileSync(path.join(root, 'Makefile'), path.join(dir, 'Makefile'));
    fs.copyFileSync(path.join(root, 'go.mod'), path.join(dir, 'go.mod'));
    const log = path.join(dir, 'calls');
    script(path.join(dir, 'bin', 'go'), `
if [ "$*" = 'env GOOS' ]; then echo linux; exit; fi
printf 'go|%s\n' "$*" >> "$LINT_TEST_LOG"
if [ "$LINT_TEST_FAILURE" = fix ]; then exit 42; fi
`);
    script(path.join(dir, 'bin', 'golangci-lint'), `
if [ "$*" = 'version --short' ]; then
  if [ "$LINT_TEST_FAILURE" = version ]; then echo 0.0.1; else echo '${version}'; fi
  exit
fi
printf 'lint|%s/%s|%s\n' "$GOOS" "$GOARCH" "$*" >> "$LINT_TEST_LOG"
if [ "$LINT_TEST_FAILURE" = format ] && [ "$1" = fmt ]; then exit 42; fi
if [ "$LINT_TEST_FAILURE" = darwin ] && [ "$GOOS" = darwin ]; then exit 42; fi
`);
    const result = run('make', ['--no-print-directory', 'lint'], dir, {
      GOLANGCI_LINT: 'golangci-lint', GO: 'go', GOOS: 'linux', GOARCH: 'amd64',
      LINT_TARGETS: 'linux/amd64 darwin/amd64 windows/amd64',
      MAKEFLAGS: '', MFLAGS: '', LINT_TEST_LOG: log, LINT_TEST_FAILURE: failure,
    });
    assert.equal(result.status, failure ? 2 : 0, result.stderr);
    const calls = fs.existsSync(log) ? fs.readFileSync(log, 'utf8').trim().split('\n') : [];
    if (failure === 'version') {
      assert.deepEqual(calls, []);
    } else if (failure === 'format') {
      assert.deepEqual(calls, ['lint|linux/amd64|fmt --diff ./...']);
    } else {
      assert.equal(calls.filter(line => line === 'go|fix -diff ./...').length, 1);
      const targets = calls.filter(line => line.endsWith('|run ./...')).map(line => line.split('|')[1]);
      assert.deepEqual(targets, failure === 'fix' ? [] : failure === 'darwin' ? ['linux/amd64', 'darwin/amd64'] : ['linux/amd64', 'darwin/amd64', 'windows/amd64']);
      assert.equal(calls.some(line => line.startsWith('go|vet ')), false);
    }
  });
}

for (const scenario of ['valid', 'corrupt', 'wrong-version']) {
  test(`lint installer checks archive before installation: ${scenario}`, unix, t => {
    const dir = fixture(t);
    const packageName = `golangci-lint-${version}-linux-amd64`;
    const payload = path.join(dir, packageName);
    fs.mkdirSync(payload);
    script(path.join(payload, 'golangci-lint'), `echo executed >> "$LINT_TEST_EXEC_LOG"\necho '${scenario === 'wrong-version' ? '0.0.1' : version}'\n`);
    const archive = path.join(dir, 'archive.tar.gz');
    const packed = spawnSync('tar', ['-czf', archive, '-C', dir, packageName]);
    assert.equal(packed.status, 0);
    const checksum = createHash('sha256').update(fs.readFileSync(archive)).digest('hex');
    fs.writeFileSync(path.join(dir, 'scripts/golangci-lint-checksums.txt'), `${checksum}  ${packageName}.tar.gz\n`);
    script(path.join(dir, 'bin', 'uname'), '[ "$1" = -s ] && echo Linux || echo x86_64\n');
    script(path.join(dir, 'bin', 'curl'), 'while [ "$#" -gt 0 ]; do\n if [ "$1" = -o ]; then cp "$LINT_TEST_ARCHIVE" "$2"; exit; fi\n shift\ndone\nexit 1\n');
    if (scenario === 'corrupt') fs.appendFileSync(archive, 'corrupt');
    const installed = path.join(dir, 'installed');
    const executed = path.join(dir, 'executed');
    const result = run('sh', ['scripts/install-golangci-lint.sh', installed], dir, {
      LINT_TEST_ARCHIVE: archive, LINT_TEST_EXEC_LOG: executed,
    });
    assert.equal(result.status, scenario === 'valid' ? 0 : 1, result.stderr);
    assert.equal(fs.existsSync(path.join(installed, 'golangci-lint')), scenario === 'valid');
    assert.equal(fs.existsSync(executed), scenario !== 'corrupt');
    if (scenario === 'corrupt') assert.match(result.stderr, /Checksum mismatch/);
    if (scenario === 'wrong-version') assert.match(result.stderr, /version mismatch/);
  });
}
