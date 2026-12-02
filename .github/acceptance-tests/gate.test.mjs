import assert from 'node:assert/strict';
import test from 'node:test';
import { existsSync, readFileSync } from 'node:fs';

const workflow = readFileSync(new URL('../workflows/test.yml', import.meta.url), 'utf8');
const sections = workflow.split(/^  (?=[a-z][a-z-]*:\n)/m);
const job = id => {
  const section = sections.find(part => part.startsWith(`${id}:\n`));
  assert.ok(section, `${id} job exists`);
  return section;
};

test('QA depends on selection, compilation, lint and module/unit checks', () => {
  const qa = job('acceptance-tests');
  const dependencies = /^    needs: \[([^\]]+)\]$/m.exec(qa);
  assert.ok(dependencies, 'QA must declare its prerequisites');
  assert.deepEqual(dependencies[1].split(',').map(id => id.trim()).sort(), ['build', 'lint', 'select-acceptance', 'test']);
  assert.match(qa, /^    if: needs\.select-acceptance\.outputs\.suites != '\[\]'$/m);
  assert.doesNotMatch(qa, /always\(|continue-on-error:/);
  assert.match(qa, /^    uses: \.\/\.github\/workflows\/acceptance-test\.yaml$/m);
});

test('the gate jobs execute the required commands without ignoring failures', () => {
  assert.match(job('build'), /^      native: true$/m);
  const build = readFileSync(new URL('../workflows/build.yml', import.meta.url), 'utf8');
  assert.match(build, /run: go build -v \.\/\.\.\./);
  assert.match(job('lint'), /run: make lint/);
  assert.match(job('test'), /run: go mod tidy -diff/);
  assert.match(job('test'), /^      - run: go test -v -cover \.\/\.\.\.$/m);
  assert.match(job('test'), /^        run: env -u TF_ACC go test -tags=nonblocking -run '\^\$' \.\/\.\.\.$/m);
  assert.doesNotMatch(job('test'), /-skip/);
  assert.doesNotMatch(job('test'), /make test|-timeout=|-parallel=/);
  for (const id of ['build', 'select-acceptance', 'lint', 'test']) {
    assert.doesNotMatch(job(id), /continue-on-error:|always\(/);
  }
});

test('one PR entry point covers documentation without a second acceptance trigger', () => {
  assert.match(workflow, /^  pull_request:\n    types: \[opened, synchronize, reopened\]$/m);
  assert.doesNotMatch(workflow, /paths-ignore:/);
  assert.equal(existsSync(new URL('../workflows/acceptance-tests.yaml', import.meta.url)), false);
});

test('release-only success requires the full QA matrix and normal validation without permitted skips', () => {
  const marker = job('release-acceptance');
  assert.match(marker, /^    name: Release acceptance$/m);
  assert.match(marker, /^    needs: \[select-acceptance, validation, acceptance-tests\]$/m);
  assert.match(marker, /^    if: needs\.select-acceptance\.outputs\.suites != '\[\]'$/m);
  assert.match(marker, /uses: re-actors\/alls-green@/);
  assert.doesNotMatch(marker, /allowed-skips:|continue-on-error:|always\(/);
});

test('release-please opens release PRs with the cw-release-helper-public app token and a read-only GITHUB_TOKEN', () => {
  const writer = readFileSync(new URL('../workflows/release-please.yaml', import.meta.url), 'utf8');
  assert.match(writer, /doppler-token: \$\{\{ secrets\.DOPPLER_RELEASE_HELPER_TOKEN \}\}/);
  assert.match(writer, /uses: actions\/create-github-app-token@[0-9a-f]{40}/);
  assert.match(writer, /token: \$\{\{ steps\.app-token\.outputs\.token \}\}/);
  assert.match(writer, /permissions:\n      contents: read\n    steps:/);
  assert.doesNotMatch(writer, /github\.token|contents: write|pull-requests: write|ORG_RENOVATE/);
  assert.match(workflow, /^  pull_request:\n    types: \[opened, synchronize, reopened\]$/m);
  assert.match(job('acceptance-tests'), /^    uses: \.\/\.github\/workflows\/acceptance-test\.yaml$/m);
  assert.doesNotMatch(workflow, /approve-acceptance:|name: release-acceptance\n|environment:/);
});

test('release acceptance has no direct non-blocking dependency', () => {
  assert.doesNotMatch(job('release-acceptance'), /nonblocking/);
  assert.doesNotMatch(job('validation'), /needs:.*nonblocking/);
});
