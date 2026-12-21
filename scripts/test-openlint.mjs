#!/usr/bin/env node
// Copyright 2026 Dave Shanley / Quobix / Princess Beef Heavy Industries, LLC
// SPDX-License-Identifier: MIT

import { execFileSync } from 'node:child_process';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, writeFileSync, unlinkSync } from 'node:fs';
import { dirname, resolve, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const cache = join(root, '.cache', 'openlint');
const conformanceRevision = '8bbb2056517deeaf263be26ab99974a6fa8c8e28';
const specRevision = '9fbc9504382097a1c012b5dde18ed50ef8e0c574';
const specCount = 274;
const interopCount = 14;
mkdirSync(cache, { recursive: true });
function command(executable, args, cwd = root) {
  return execFileSync(executable, args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim();
}
function checkout(name, revision) {
  const path = join(cache, name + '-' + revision.slice(0, 12));
  if (!existsSync(path)) {
    command('git', ['clone', '--quiet', '--no-checkout', `https://github.com/openlint/${name}.git`, path]);
    command('git', ['checkout', '--quiet', '--detach', revision], path);
  }
  if (command('git', ['rev-parse', 'HEAD'], path) !== revision || command('git', ['status', '--porcelain', '--untracked-files=no'], path)) {
    throw new Error(`${path} must be clean at ${revision}; preserve any local work before replacing the cache`);
  }
  return path;
}
const suite = checkout('conformance', conformanceRevision);
const spec = checkout('spec', specRevision);
const bin = join(cache, 'bin');
mkdirSync(bin, { recursive: true });
const head = command('git', ['rev-parse', 'HEAD']);
const dirty = Boolean(command('git', ['status', '--porcelain']));
const version = `0.0.0-openlint.${head.slice(0, 12)}${dirty ? '.dirty' : ''}`;
command('go', ['build', '-ldflags', `-X main.version=${version} -X main.commit=${head}`, '-o', join(bin, 'vacuum'), '.']);
writeFileSync(join(cache, 'build.json'), JSON.stringify({
  head, dirty, version, specRevision, conformanceRevision,
  binarySHA256: createHash('sha256').update(readFileSync(join(bin, 'vacuum'))).digest('hex'),
}, null, 2) + '\n');
let runner = readFileSync(join(suite, 'run.mjs'), 'utf8');
function replace(before, after) {
  if (!runner.includes(before)) throw new Error(`Pinned runner changed: ${before}`);
  runner = runner.replace(before, after);
}
// Limit the dashboard run to this build. Keep the upstream adapter and matcher intact.
replace('const tools = Object.keys(adapters);', 'const tools = ["vacuum"];');
replace('Math.max(2, cpus().length)', '4');
const cases = join(spec, 'v1/conformance');
const env = { ...process.env, VACUUM_NO_UPDATE_CHECK: 'true' };
const temporary = join(suite, `.vacuum-runner-${process.pid}.mjs`);
try {
  writeFileSync(temporary, runner);
  execFileSync(process.execPath, [temporary, '--bin', bin, '--spec', cases], {
    cwd: suite, stdio: 'inherit', env,
  });
} finally {
  if (existsSync(temporary)) unlinkSync(temporary);
}
const matrix = join(suite, 'results/matrix.json');
const result = JSON.parse(readFileSync(matrix, 'utf8'));
assert.equal(result.suites.spec.length, specCount);
assert.equal(result.suites.interop.length, interopCount);
const failures = Object.entries(result.suites).flatMap(([name, cases]) => cases
  .filter(c => c.results.vacuum?.status !== 'exact')
  .map(c => `${name}/${c.id}: ${c.results.vacuum?.status ?? 'missing'}`));
if (failures.length) throw new Error(`${failures.length} cases are not exact:\n${failures.join('\n')}`);
console.log(`Dashboard exact matches include ${specCount} spec and ${interopCount} interop cases. See ${matrix}`);

// The standalone runner checks the full source path on stdout. Omitting a
// registry makes every case mandatory, including proposed requirements.
const report = join(cache, 'standalone.json');
execFileSync(process.execPath, [
  join(suite, 'bin/openlint-conformance.mjs'), cases,
  '--linter', './vacuum spectral-report --openlint --stdout -r {ruleset} {document}',
  '--json', report,
], { cwd: bin, stdio: 'inherit', env });
const standalone = JSON.parse(readFileSync(report, 'utf8'));
assert.equal(standalone.summary.pass, specCount);
console.log(`Standalone passed all ${specCount} cases. See ${report}`);
