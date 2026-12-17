import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';

// Exercise the actual github-script body rather than a copy of the guard.
const workflow = readFileSync(new URL('../workflows/acceptance-test.yaml', import.meta.url), 'utf8');
const block = /^          script: \|\n((?:            .*\n)+)/m.exec(workflow);
assert.ok(block, 'the reusable acceptance workflow must contain the freshness script');
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
const guard = new AsyncFunction('github', 'context', 'core', 'process', block[1].replace(/^ {12}/gm, ''));
const head = 'a'.repeat(40);
const newerHead = 'b'.repeat(40);
const branch = 'release-please--branches--main';
const repo = { full_name: 'public/fixture' };
const context = (sha = head) => ({
  eventName: 'push', repo: { owner: 'public', repo: 'fixture' },
  ref: `refs/heads/${branch}`, sha, payload: { deleted: false, after: sha },
});
const releasePR = (sha = head) => ({
  state: 'open', head: { ref: branch, sha, repo }, base: { ref: 'main', repo },
});

test('the caller explicitly grants the reusable QA jobs their required permissions', () => {
  const caller = readFileSync(new URL('../workflows/release-acceptance.yml', import.meta.url), 'utf8');
  const job = caller.split('\n  acceptance-tests:\n')[1];
  assert.ok(job, 'the acceptance caller job exists');
  const permissions = /^    permissions:\n((?:      .*\n)+)/m.exec(job);
  assert.ok(permissions, 'the caller must set its permission ceiling explicitly');
  const actual = Object.fromEntries(permissions[1].trim().split('\n').map(line => line.trim().split(': ')));
  assert.deepEqual(actual, { contents: 'read', 'pull-requests': 'read', packages: 'read', checks: 'write' });
});

test('the reusable QA workflow receives the PR number and reports on the pushed revision', () => {
  assert.match(workflow, /      pr-number:\n(?:        .*\n)*?        type: number$/m);
  assert.match(workflow, /PR_NUMBER: \$\{\{ inputs\.pr-number \}\}/);
  assert.match(workflow, /head_sha: context\.sha,/);
  assert.doesNotMatch(workflow, /context\.payload\.pull_request/);
});

test('all QA jobs guard checkout of the pushed SHA and every resource command', () => {
  const sections = workflow.split(/^  (?=[a-z][a-z-]*:\n)/m);
  const isGuard = step => /^(?:&current-pr\n|\*current-pr\n)/.test(step) || step.includes('with: *current-pr-check');
  for (const id of ['sweep', 'test', 'nonblocking']) {
    const section = sections.find(part => part.startsWith(`${id}:\n`));
    assert.ok(section, `${id} job exists`);
    assert.match(section, /^    environment: QA$/m);
    const steps = section.split('    steps:\n')[1].split(/^      - /m).slice(1);
    assert.ok(isGuard(steps[0]), `${id}: guard before checkout`);
    assert.match(steps[1], /^uses: actions\/checkout@/);
    assert.match(steps[1], /ref: \$\{\{ github\.sha \}\}/);
    assert.match(steps[1], /persist-credentials: false/);
    const target = id === 'sweep' ? 'make testacc-sweep' : id === 'nonblocking' ? 'make testacc-nonblocking' : 'make testacc SUITES=';
    const commands = steps.filter(step => step.includes(target));
    assert.ok(commands.length, `${id}: resource command exists`);
    for (const command of commands) {
      const guard = steps[steps.indexOf(command) - 1];
      assert.ok(guard && isGuard(guard), `${id}: guard immediately before each QA command`);
      assert.equal(guard.match(/^        if: .*$/m)?.[0], command.match(/^        if: .*$/m)?.[0]);
    }
  }
});

async function check(ctx, current, { error, prNumber = '7' } = {}) {
  const calls = [];
  const messages = [];
  const github = { rest: { pulls: { get: async parameters => {
    calls.push(parameters);
    if (error) throw error;
    return { data: current };
  } } } };
  await guard(github, ctx, { info: message => messages.push(message) }, { env: { PR_NUMBER: prNumber } });
  return { calls, messages };
}

test('the release branch push at the current open PR head passes the workflow guard', async () => {
  const result = await check(context(), releasePR());
  assert.deepEqual(result.calls, [{ owner: 'public', repo: 'fixture', pull_number: 7 }]);
  assert.deepEqual(result.messages, [`Verified current PR head ${head}.`]);
});

test('closed, stale, retargeted, forked and malformed PRs cannot run a QA phase', async () => {
  const pr = releasePR();
  for (const current of [
    { ...pr, state: 'closed' }, releasePR(newerHead),
    { ...pr, base: { ...pr.base, ref: 'other' } },
    { ...pr, head: { ...pr.head, ref: 'other' } },
    { ...pr, base: { ...pr.base, repo: { full_name: 'other/fixture' } } },
    { ...pr, head: { ...pr.head, repo: { full_name: 'other/fixture' } } },
    { ...pr, head: { sha: head } }, { ...pr, base: null }, {}, null,
  ]) {
    await assert.rejects(check(context(), current));
  }
});

test('API failures cannot approve queued work', async () => {
  for (const message of ['unauthorized', 'rate limited', 'network failure']) {
    const error = new Error(message);
    await assert.rejects(check(context(), null, { error }), actual => actual === error);
  }
});

test('only release-branch pushes with an immutable SHA may run the reusable workflow', async () => {
  const ctx = context();
  for (const update of [
    { eventName: 'pull_request' }, { eventName: 'workflow_dispatch' },
    { ref: 'refs/heads/main' }, { ref: `refs/tags/${branch}` },
    { payload: { deleted: true, after: head } }, { payload: {} },
    { sha: 'invalid' }, { payload: { deleted: false, after: newerHead } },
  ]) {
    await assert.rejects(check({ ...ctx, ...update }, releasePR()));
  }
  for (const prNumber of ['', '0', '-1', '3.5', 'invalid']) {
    await assert.rejects(check(ctx, releasePR(), { prNumber }));
  }
});

test('only the newer of two queued revisions can pass once the head changes', async () => {
  const current = releasePR(newerHead);
  await assert.rejects(check(context(), current));
  await check(context(newerHead), current);
});

test('a revision that passes before sweeping is rejected before testing if the head changes', async () => {
  await check(context(), releasePR());
  await assert.rejects(check(context(), releasePR(newerHead)));
});
