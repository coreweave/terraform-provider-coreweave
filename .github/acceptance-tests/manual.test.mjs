import assert from 'node:assert/strict';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { plan, verifyQA, verifyRelease } from './manual.mjs';

const endpoint = 'https://fixture.test.coreweave.com';
const qa = { COREWEAVE_API_ENDPOINT: endpoint, TEST_ACC_QA_ENDPOINT: endpoint };

test('symlinked entry point reports usage errors', t => {
  const dir = mkdtempSync(tmpdir() + '/manual-test-');
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const link = dir + '/manual.mjs';
  symlinkSync(import.meta.dirname + '/manual.mjs', link);
  const result = spawnSync(process.execPath, [link], { encoding: 'utf8' });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /Usage/);
});

test('release checks pass GitHub credentials and config paths only to gh', t => {
  const dir = mkdtempSync(tmpdir() + '/manual-test-');
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(dir + '/git', `#!/bin/sh
    test -z "$GH_TOKEN$GITHUB_TOKEN$GH_CONFIG_DIR$XDG_CONFIG_HOME$COREWEAVE_API_TOKEN" || exit 1
    if [ "$*" = "rev-parse HEAD" ]; then echo abc; fi
  `, { mode: 0o700 });
  for (const key of ['GH_TOKEN', 'GH_CONFIG_DIR', 'XDG_CONFIG_HOME', 'GITHUB_TOKEN']) {
    // Return an invalid PR so the runner stops before any QA request.
    writeFileSync(dir + '/gh', `#!/bin/sh
      test "$${key}" = fixture && test -z "$COREWEAVE_API_TOKEN" || exit 1
      echo '{}'
    `, { mode: 0o700 });
    const result = spawnSync(process.execPath, [import.meta.dirname + '/manual.mjs', '42', 'cks'], {
      encoding: 'utf8', env: { ...qa, PATH: dir, [key]: 'fixture', COREWEAVE_API_TOKEN: 'qa-fixture' },
    });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Expected the current open release PR head/, key + ': ' + result.stderr);
  }
});

test('default is read-only and rejects unsafe inputs', () => {
  assert.deepEqual(plan(['42', 'cks'], qa).commands, []);
  for (const args of [['42', 'all'], ['42', 'cks', 'run'], ['42', 'cks', 'required', 'extra'], ['-1', 'cks']]) {
    assert.throws(() => plan(args, qa));
  }
  assert.throws(() => plan(['42', 'cks'], {}));
  for (const env of [
    { COREWEAVE_API_ENDPOINT: 'https://untrusted.invalid', TEST_ACC_QA_ENDPOINT: 'https://untrusted.invalid' },
    { COREWEAVE_API_ENDPOINT: endpoint + '/path', TEST_ACC_QA_ENDPOINT: endpoint + '/path' },
    { TEST_ACC_QA_ENDPOINT: 'https://other.test.coreweave.com' },
    { COREWEAVE_API_ENDPOINT: 'https://api.coreweave.com', TEST_ACC_QA_ENDPOINT: 'https://api.coreweave.com' },
    { COREWEAVE_API_ENDPOINT: 'https://api.coreweave.com' },
    { COREWEAVE_S3_ENDPOINT: 'https://cwobject.com' }, { INFR_HOTLOAD_ACCEPTANCE: '1' },
    { INFR_ZONE: 'other' }]) assert.throws(() => plan(['42', 'inference'], { ...qa, ...env }));
});

test('storage sweeps the lab and org policies once', () => {
  for (const mode of ['preview', 'sweep']) {
    const { commands, settings } = plan(['42', 'object_storage', mode], qa);
    assert.equal(settings.COREWEAVE_S3_ENDPOINT, 'https://cwobject-staging.com');
    assert.equal(settings.TEST_ACC_SWEEP_ZONE, 'US-LAB-01A');
    assert.deepEqual(commands, [['testacc-sweep', 'SUITES=object_storage', 'SWEEP_DRY_RUN=' + (mode === 'preview')]]);
  }
});

test('local validation is limited to storage and does not allow destructive sweeps', () => {
  for (const mode of ['check', 'preview', 'required']) {
    const local = plan(['local', 'object_storage', mode], qa);
    assert.equal(local.pr, 'local');
    assert.deepEqual(local.commands, plan(['42', 'object_storage', mode], qa).commands);
    assert.equal(local.settings.TEST_ACC_SWEEP_ZONE, 'US-LAB-01A');
  }
  assert.throws(() => plan(['local', 'object_storage', 'sweep'], qa));
  assert.throws(() => plan(['local', 'cks', 'required'], qa));
});

test('release profiles isolate heavy suites and opt into registry', () => {
  for (const mode of ['required', 'nonblocking']) {
    for (const suite of ['cks', 'networking', 'iam', 'object_storage', 'inference', 'container_registry', 'observability', 'caller_identity']) {
      const settings = plan(['42', suite, mode], qa).settings;
      assert.ok(parseInt(settings.TEST_ACC_SWEEP_MIN_AGE) * 60 > parseInt(settings.TEST_ACC_TIMEOUT));
    }
  }
  const profile = suite => plan(['42', suite, 'required'], qa).settings;
  assert.equal(profile('cks').TEST_ACC_PARALLEL, '1');
  assert.equal(profile('inference').INFR_INSTANCE_ID, 'gd-1xgh200');
  assert.equal(profile('inference').INFR_ZONE, 'RNO2A');
  assert.equal(profile('container_registry').COREWEAVE_CONTAINER_REGISTRY_TEST_PREFIX, 'q-tfacc-cr-');
  assert.equal(profile('container_registry').COREWEAVE_CONTAINER_REGISTRY_TEST_ZONE, 'US-LAB-01A');
  assert.equal(plan(['42', 'observability', 'nonblocking'], qa).settings.TEST_ACC_TIMEOUT, '115m');
  for (const mode of ['required', 'nonblocking']) {
    const target = mode === 'required' ? 'testacc' : 'testacc-nonblocking';
    assert.deepEqual(plan(['42', 'iam', mode], qa).commands, [[target, 'SUITES=iam']]);
  }
});

test('closed, forked, superseded and behind-main candidates fail', () => {
  const pr = { state: 'open', base: { ref: 'main' }, head: { sha: 'abc', ref: 'release-please--branches--main',
    repo: { full_name: 'coreweave/terraform-provider-coreweave' } } };
  verifyRelease(pr, 'abc', true);
  assert.throws(() => verifyRelease(pr, 'def', true));
  assert.throws(() => verifyRelease(pr, 'abc', false));
  assert.throws(() => verifyRelease({ ...pr, state: 'closed' }, 'abc', true));
  assert.throws(() => verifyRelease({ ...pr, head: { ...pr.head, repo: null } }, 'abc', true));
});

test('verify QA identity without redirects or exposing response details', async () => {
  const env = { ...qa, COREWEAVE_API_TOKEN: 'fixture', TEST_ACC_SWEEP_ORGANIZATION_ID: 'expected',
    TEST_ACC_SWEEP_PRINCIPAL_ID: 'owner' };
  const request = async (url, options) => {
    assert.equal(url, endpoint + '/v1beta1/auth/whoami');
    assert.equal(options.redirect, 'error');
    assert.equal(options.headers.Authorization, 'Bearer fixture');
    return Response.json({ principal: { orgUid: 'expected', uid: 'owner' } });
  };
  await verifyQA(env, request);
  await assert.rejects(verifyQA({}, request), /Set the QA/);
  await assert.rejects(verifyQA(env, async () => new Response(null, { status: 401 })), /401/);
  for (const key of ['TEST_ACC_SWEEP_ORGANIZATION_ID', 'TEST_ACC_SWEEP_PRINCIPAL_ID']) {
    await assert.rejects(verifyQA({ ...env, [key]: 'different' }, request), /Unexpected QA/);
  }
});
