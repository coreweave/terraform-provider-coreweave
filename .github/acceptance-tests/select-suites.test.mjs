import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync, statSync } from 'node:fs';
import { resolveReleasePR } from './select-suites.mjs';

const sha = 'a'.repeat(40);
const branch = 'release-please--branches--main';
const repo = { owner: 'public', repo: 'fixture' };
const repository = { full_name: 'public/fixture' };
const expectedSuites = ['caller_identity', 'cks', 'container_registry', 'iam', 'inference', 'networking', 'object_storage', 'observability'];
const push = { eventName: 'push', ref: `refs/heads/${branch}`, sha, repo, payload: { after: sha, deleted: false } };
const pr = {
  number: 8,
  state: 'open',
  head: { ref: branch, sha, repo: repository },
  base: { ref: 'main', repo: repository },
};

function lookup(list) {
  const calls = [];
  const waits = [];
  const github = { rest: { pulls: { list: async query => {
    calls.push(query);
    return { data: list(calls.length) };
  } } } };
  return {
    calls, waits,
    run: (context = push) => resolveReleasePR(github, context, async ms => { waits.push(ms); }),
  };
}

test('a release branch push resolves its open PR and all suites without a delay', async () => {
  const api = lookup(() => [pr]);
  const { number, suites } = await api.run();
  assert.equal(number, pr.number);
  assert.deepEqual([...suites].sort(), expectedSuites);
  assert.deepEqual(api.waits, []);
  assert.equal(api.calls.length, 1);
  const { owner, repo: name, head, base, state } = api.calls[0];
  assert.deepEqual({ owner, repo: name, head, base, state }, { ...repo, head: `public:${branch}`, base: 'main', state: 'open' });

  const root = new URL('../../', import.meta.url);
  const makefile = readFileSync(new URL('GNUmakefile', root), 'utf8');
  const makefileSuites = makefile.match(/^SUITES\?=(.+)$/m)[1].trim().split(/\s+/).sort();
  assert.deepEqual([...suites].sort(), makefileSuites);
  for (const suite of suites) {
    assert.ok(statSync(new URL(`coreweave/${suite}/`, root)).isDirectory());
  }
});

test('an initially missing PR can appear on the final retry', async () => {
  const api = lookup(attempt => attempt === 6 ? [pr] : []);
  assert.equal((await api.run()).number, pr.number);
  assert.deepEqual(api.waits, [1000, 2000, 4000, 8000, 16000]);
});

test('an existing PR can finish updating its head during preflight', async () => {
  const previous = { ...pr, head: { ...pr.head, sha: 'b'.repeat(40) } };
  const api = lookup(attempt => attempt === 1 ? [previous] : [pr]);
  assert.equal((await api.run()).number, pr.number);
  assert.deepEqual(api.waits, [1000]);
});

test('the lookup stops before QA when no matching PR appears', async () => {
  const api = lookup(() => []);
  await assert.rejects(api.run(), /release PR/i);
  assert.equal(api.calls.length, 6);
  assert.deepEqual(api.waits, [1000, 2000, 4000, 8000, 16000]);
});

test('only non-deletion pushes of the release branch can look up a PR', async () => {
  for (const context of [
    { ...push, eventName: 'pull_request' },
    { ...push, ref: 'refs/heads/main' },
    { ...push, ref: `refs/heads/${branch}-extra` },
    { ...push, payload: { ...push.payload, deleted: true } },
    { ...push, payload: { after: sha } },
    { ...push, payload: { ...push.payload, after: 'b'.repeat(40) } },
    { ...push, sha: 'bad', payload: { after: 'bad', deleted: false } },
    { ...push, sha: '0'.repeat(40), payload: { after: '0'.repeat(40), deleted: false } },
  ]) {
    const api = lookup(() => [pr]);
    await assert.rejects(api.run(context), /push/i);
    assert.deepEqual(api.calls, []);
  }
});

test('a closed, ambiguous, stale, forked or retargeted release PR cannot qualify', async () => {
  for (const candidates of [
    [pr, { ...pr, number: 9 }],
    [{ ...pr, state: 'closed' }],
    [{ ...pr, head: { ...pr.head, sha: 'b'.repeat(40) } }],
    [{ ...pr, head: { ...pr.head, ref: `${branch}-extra` } }],
    [{ ...pr, head: { ...pr.head, repo: { full_name: 'fork/fixture' } } }],
    [{ ...pr, base: { ...pr.base, ref: 'other' } }],
    [{ ...pr, base: { ...pr.base, repo: { full_name: 'other/repo' } } }],
    [{ ...pr, number: 0 }], [{ ...pr, head: null }], [null],
  ]) {
    const api = lookup(() => candidates);
    await assert.rejects(api.run(), /release PR/i);
  }
});

test('API failures propagate immediately', async () => {
  const error = new Error('fixture request failed');
  const api = lookup(() => { throw error; });
  await assert.rejects(api.run(), actual => actual === error);
  assert.deepEqual(api.waits, []);
});
