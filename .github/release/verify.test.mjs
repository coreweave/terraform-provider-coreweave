import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdtempSync, writeFileSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const head = 'a'.repeat(40);
const commit = 'b'.repeat(40);
const tree = 'c'.repeat(40);
const repo = 'public/fixture';
const pr = { merged: true, state: 'closed', merge_commit_sha: commit,
  head: { sha: head, ref: 'release-please--branches--main', repo: { full_name: repo } },
  base: { ref: 'main', repo: { full_name: repo } } };
const associatedPR = { ...pr, merged: undefined, number: 7, merged_at: '2026-11-06T23:18:30Z' };
const publishedCandidate = `commit=${commit}\npr-number=7\n`;
const check = { name: 'Release acceptance for PR #7', conclusion: 'success' };
const validation = { name: 'PR validation', conclusion: 'success' };
const validationRun = { id: 123, run_number: 8, display_title: 'Tests for PR #7', head_repository: { full_name: repo } };
const acceptanceRun = { id: 456, run_number: 12, head_repository: { full_name: repo } };
const script = fileURLToPath(new URL('./verify.sh', import.meta.url));

function run(t, overrides = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'release-gate-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const output = join(dir, 'output');
  writeFileSync(output, '');
  writeFileSync(join(dir, 'responses.json'), JSON.stringify({ pr, associations: [[associatedPR]],
    validationRuns: [validationRun], acceptanceRuns: [acceptanceRun], validationChecks: [validation],
    checks: [check], headTree: tree, mergeTree: tree, ...overrides }));
  writeFileSync(join(dir, 'mock.mjs'), `
    import { readFileSync } from 'node:fs';
    const data = JSON.parse(readFileSync(process.env.RESPONSES));
    const args = process.argv.slice(2);
    if (data.apiError) process.exit(1);
    if (args[0] === 'api' && args[1] === '--paginate' && args[2]?.includes('/actions/workflows/')) {
      const url = new URL(args[2], 'https://api.github.com/');
      const qa = url.pathname.endsWith('/release-acceptance.yml/runs');
      if (url.pathname !== '/repos/public/fixture/actions/workflows/' + (qa ? 'release-acceptance.yml' : 'test.yml') + '/runs' ||
          url.searchParams.get('event') !== (qa ? 'push' : 'pull_request') ||
          url.searchParams.get('branch') !== 'release-please--branches--main' || url.searchParams.get('head_sha') !== '${head}') process.exit(99);
      console.log(JSON.stringify({ workflow_runs: qa ? data.acceptanceRuns : data.validationRuns }));
    } else if (args[0] === 'run' && args[1] === 'watch') {
      if (!['123','456'].includes(args[2]) || !args.includes('--exit-status')) process.exit(99);
      process.exit((args[2] === '123' ? data.validationWatchExit : data.watchExit) ?? 0);
    } else if (args[0] === 'run' && args[1] === 'view') {
      if (!['123','456'].includes(args[2])) process.exit(99);
      console.log(JSON.stringify({ jobs: args[2] === '123' ? data.validationChecks : data.checks }));
    } else if (args[0] === 'api' && args[1] === '--paginate' && args[2] === 'repos/public/fixture/commits/${commit}/pulls') {
      for (const page of data.associations) console.log(JSON.stringify(page));
    } else if (args[1] === 'repos/public/fixture/pulls/7') {
      if (data.unexpectedCandidate) process.exit(99);
      console.log(JSON.stringify(data.pr));
    } else if (args[1] === 'repos/public/fixture/git/commits/${head}') {
      console.log(data.headTree);
    } else if (args[1] === 'repos/public/fixture/git/commits/${commit}') {
      console.log(data.mergeTree);
    } else {
      console.error('Unexpected gh invocation', args); process.exit(99);
    }
  `);
  writeFileSync(join(dir, 'gh'), '#!/bin/sh\nexec "$NODE" "$MOCK" "$@"\n', { mode: 0o755 });
  const result = spawnSync('bash', [script], { encoding: 'utf8', env: { ...process.env,
    PATH: `${dir}:${process.env.PATH}`, NODE: process.execPath, MOCK: join(dir, 'mock.mjs'), RESPONSES: join(dir, 'responses.json'),
    PR_NUMBER: overrides.number ?? '7', GITHUB_REPOSITORY: repo, GITHUB_OUTPUT: output,
    GITHUB_EVENT_NAME: overrides.event ?? 'workflow_dispatch', GITHUB_SHA: overrides.sha ?? commit } });
  return { ...result, output: readFileSync(output, 'utf8') };
}

test('a fully validated merged candidate exports the exact merge commit', t => {
  const result = run(t);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.output, publishedCandidate);
});

test('a push finds the exact merged release PR and runs the normal acceptance gate', t => {
  const result = run(t, { event: 'push', number: '', associations: [[], [associatedPR]] });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.output, publishedCandidate);

  const failedGate = run(t, { event: 'push', checks: [] });
  assert.notEqual(failedGate.status, 0);
  assert.equal(failedGate.output, '');
});

test('an ordinary push or unrelated association does not select a release', t => {
  for (const associations of [[[]], [[
    { ...associatedPR, merged_at: null },
    { ...associatedPR, merge_commit_sha: head },
    { ...associatedPR, head: { ...pr.head, ref: 'ordinary-change' } },
    { ...associatedPR, head: { ...pr.head, repo: { full_name: 'fork/fixture' } } },
    { ...associatedPR, base: { ...pr.base, ref: 'other' } },
  ]]]) {
    const result = run(t, { event: 'push', associations, unexpectedCandidate: true });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.output, '');
  }
});

test('push discovery fails closed on API errors, ambiguity or a changed merge SHA', t => {
  for (const overrides of [{ apiError: true }, { associations: [[associatedPR, { ...associatedPR, number: 8 }]] },
    { pr: { ...pr, merge_commit_sha: head } }, { sha: 'invalid' }]) {
    const result = run(t, { event: 'push', ...overrides });
    assert.notEqual(result.status, 0);
    assert.equal(result.output, '');
  }
});

test('manual recovery can select an older merge commit', t => {
  const result = run(t, { sha: 'd'.repeat(40) });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.output, publishedCandidate);
});

test('missing, duplicate, unsuccessful or unrelated release checks block publication', t => {
  for (const checks of [[], [check, check], ...['failure', 'cancelled', 'skipped', 'neutral', null].map(conclusion => [{ ...check, conclusion }]),
    [{ ...check, name: 'PR validation' }], [{ ...check, name: 'Release acceptance' }],
    [{ ...check, name: 'Release acceptance for PR #8' }]]) {
    const result = run(t, { checks });
    assert.notEqual(result.status, 0, JSON.stringify(checks));
    assert.equal(result.output, '');
  }
});

test('publication requires the PR validation job in the candidate PR run', t => {
  for (const validationChecks of [[], [validation, validation], [check], [{ ...validation, conclusion: 'skipped' }]]) {
    const result = run(t, { validationChecks });
    assert.notEqual(result.status, 0, JSON.stringify(validationChecks));
    assert.equal(result.output, '');
  }
});

test('publication identifies the candidate PR and release branch runs among other runs at the same SHA', t => {
  const anotherPR = { ...validationRun, id: 321, run_number: 10, display_title: 'Tests for PR #8' };
  const fork = { ...validationRun, id: 654, run_number: 11, head_repository: { full_name: 'fork/fixture' } };
  const olderAcceptance = { ...acceptanceRun, id: 455, run_number: 11 };
  const result = run(t, { validationRuns: [anotherPR, fork, validationRun], acceptanceRuns: [olderAcceptance, acceptanceRun] });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.output, publishedCandidate);

  for (const overrides of [{ validationRuns: [anotherPR, fork] }, { acceptanceRuns: [] }, { validationRuns: [] }]) {
    const missing = run(t, overrides);
    assert.notEqual(missing.status, 0);
    assert.equal(missing.output, '');
  }
});

test('unmerged, forked, unrelated and malformed release PRs block publication', t => {
  for (const metadata of [{ ...pr, merged: false }, { ...pr, state: 'open' },
    { ...pr, head: { ...pr.head, ref: 'renovate/dependencies' } },
    { ...pr, head: { ...pr.head, repo: { full_name: 'fork/fixture' } } },
    { ...pr, base: { ...pr.base, ref: 'other' } },
    { ...pr, base: { ...pr.base, repo: { full_name: 'other/repo' } } },
    { ...pr, merge_commit_sha: 'bad' }, {}, null]) {
    const result = run(t, { pr: metadata });
    assert.notEqual(result.status, 0);
    assert.equal(result.output, '');
  }
});

test('API errors, pending/failed checks and untested merge changes cannot export a candidate', t => {
  for (const overrides of [{ apiError: true }, { watchExit: 1 }, { watchExit: 8 }, { validationWatchExit: 1 },
    { mergeTree: 'd'.repeat(40) }, { headTree: 'null', mergeTree: 'null' }, { number: '7; invalid' }]) {
    const result = run(t, overrides);
    assert.notEqual(result.status, 0);
    assert.equal(result.output, '');
  }
});

test('automatic and manual publication share the gate before candidate code and signing', () => {
  const workflow = readFileSync(new URL('../workflows/release.yml', import.meta.url), 'utf8');
  assert.match(workflow, /push:\n    branches: \[main\]/);
  assert.doesNotMatch(workflow, /pull_request_target/);
  assert.match(workflow, /release-pr:/);
  assert.doesNotMatch(workflow, /git-tag:|workflow_call:/);
  assert.match(workflow, /ref: \$\{\{ github\.sha \}\}\n          persist-credentials: false/);
  assert.match(workflow, /actions: read/);
  assert.match(workflow, /actions: write/);
  assert.match(workflow, /gh workflow run release-please\.yaml/);
  assert.match(workflow, /goreleaser:\n    concurrency:[\s\S]*?needs: validation\n    if: needs\.validation\.outputs\.commit != ''/);
  assert.match(workflow, /PR_NUMBER: \$\{\{ needs\.validation\.outputs\.pr-number \}\}/);
  assert.match(workflow, /ref: \$\{\{ needs\.validation\.outputs\.commit \}\}/);
  const writer = readFileSync(new URL('../workflows/release-please.yaml', import.meta.url), 'utf8');
  assert.match(writer, /skip-github-release: true/);
  assert.match(writer, /token: \$\{\{ steps\.app-token\.outputs\.token \}\}/);
  assert.doesNotMatch(writer, /uses: \.\/\.github\/workflows\/release\.yml/);
});

test('publication checks do not become prerequisites for the selected Tests run', t => {
  const result = run(t, { checks: [check, { name: 'validation', conclusion: null, event: 'push' }] });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.output, publishedCandidate);
});
