import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';

const readWorkflow = name => readFileSync(new URL('../workflows/' + name, import.meta.url), 'utf8');
const prWorkflow = readWorkflow('test.yml');
const job = (workflow, id) => {
  const section = workflow.split(/^  (?=[a-z][a-z-]*:\n)/m).find(part => part.startsWith(id + ':\n'));
  assert.ok(section, id + ' job exists');
  return section;
};

test('pull requests run validation without requesting QA or inheriting secrets', () => {
  assert.match(prWorkflow, /^  pull_request:\n    types: \[opened, synchronize, reopened\]$/m);
  assert.match(prWorkflow, /^run-name: 'Tests for PR #\$\{\{ github\.event\.pull_request\.number \}\}'$/m);
  assert.doesNotMatch(prWorkflow, /paths-ignore:|environment:|secrets:|secrets\.|checks: write|acceptance-test\.yaml|approve-acceptance:/);
  const validation = job(prWorkflow, 'validation');
  assert.match(validation, /^    needs: \[build, lint, generate, snapshot-build, test, pr-title-format, workflow-tests\]$/m);
  assert.match(validation, /always\(\)/);
  assert.doesNotMatch(validation, /allowed-skips:|continue-on-error:/);
});

test('PR validation executes its build, lint, unit and workflow tests', () => {
  assert.match(job(prWorkflow, 'build'), /^      native: true$/m);
  assert.match(readWorkflow('build.yml'), /run: go build -v \.\/\.\.\./);
  assert.match(job(prWorkflow, 'lint'), /run: make lint/);
  const unit = job(prWorkflow, 'test');
  assert.match(unit, /run: go mod tidy -diff/);
  assert.match(unit, /^      - run: go test -v -cover \.\/\.\.\.$/m);
  assert.match(unit, /^        run: env -u TF_ACC go test -tags=nonblocking -run '\^\$' \.\/\.\.\.$/m);
  assert.match(job(prWorkflow, 'workflow-tests'), /node --test \.github\/acceptance-tests\/\*\.test\.mjs \.github\/release\/\*\.test\.mjs/);
  assert.doesNotMatch(unit, /-skip|make test|-timeout=|-parallel=/);
});

test('only release branch pushes can select a PR and start the full QA matrix', () => {
  const workflow = readWorkflow('release-acceptance.yml');
  assert.match(workflow, /^on:\n  push:\n    branches: \[release-please--branches--main\]$/m);
  assert.doesNotMatch(workflow, /pull_request:|pull_request_target:|workflow_dispatch:|secrets: inherit|acceptance-approval/);
  const select = job(workflow, 'select-acceptance');
  assert.match(select, /resolveReleasePR\(github, context\)/);
  assert.match(select, /core\.setOutput\('pr-number', number\)/);
  assert.match(select, /core\.setOutput\('suites', suites\)/);
  assert.doesNotMatch(select, /environment:|secrets[.:]|: write/);
  const matrix = job(workflow, 'acceptance-tests');
  assert.match(matrix, /^    needs: select-acceptance$/m);
  assert.match(matrix, /suite: \$\{\{ fromJSON\(needs\.select-acceptance\.outputs\.suites\) \}\}/);
  assert.match(matrix, /pr-number: \$\{\{ fromJSON\(needs\.select-acceptance\.outputs\.pr-number\) \}\}/);
  assert.match(matrix, /suite: \$\{\{ matrix\.suite \}\}/);
  assert.match(matrix, /uses: \.\/\.github\/workflows\/acceptance-test\.yaml/);
  assert.match(matrix, /fail-fast: false/);
  assert.doesNotMatch(matrix, /continue-on-error:|always\(/);
});

test('the release branch passes only the shared QA API token to acceptance', () => {
  const matrix = job(readWorkflow('release-acceptance.yml'), 'acceptance-tests');
  const workflow = readWorkflow('acceptance-test.yaml');
  const expectedMapping = '      COREWEAVE_API_TOKEN: ${{ secrets.COREWEAVE_API_TOKEN }}';
  assert.equal(matrix.match(/^    secrets:\n((?:      .+\n)+)/m)?.[1].trimEnd(), expectedMapping);
  assert.equal(workflow.match(/^    secrets:\n((?:      .+\n)+)/m)?.[1].trimEnd(),
    '      COREWEAVE_API_TOKEN:\n        required: true');
});

test('all suites use the shared QA API and object storage uses QA S3', () => {
  const workflow = readWorkflow('acceptance-test.yaml');
  for (const id of ['sweep', 'test', 'nonblocking']) {
    const section = job(workflow, id);
    assert.ok(section.includes("TEST_ACC_SWEEP_ZONE: ${{ inputs.suite == 'inference' && 'RNO2A' || 'US-LAB-01A' }}"));
    assert.match(section, /^      COREWEAVE_API_ENDPOINT: \$\{\{ vars\.COREWEAVE_API_ENDPOINT \}\}$/m);
    assert.match(section, /^      COREWEAVE_API_TOKEN: \$\{\{ secrets\.COREWEAVE_API_TOKEN \}\}$/m);
  }
  assert.match(workflow, /^env:\n  COREWEAVE_S3_ENDPOINT: \$\{\{ inputs\.suite == 'object_storage' && 'https:\/\/cwobject-staging\.com' \|\| '' \}\}$/m);
});

test('the release acceptance result requires successful selection and all blocking suites', () => {
  const marker = job(readWorkflow('release-acceptance.yml'), 'release-acceptance');
  assert.ok(marker.includes("    name: 'Release acceptance for PR #${{ needs.select-acceptance.outputs.pr-number }}'"));
  assert.match(marker, /^    needs: \[select-acceptance, acceptance-tests\]$/m);
  assert.match(marker, /always\(\)/);
  assert.match(marker, /uses: re-actors\/alls-green@[a-f0-9]{40}/);
  assert.match(marker, /jobs: \$\{\{ toJSON\(needs\) \}\}/);
  assert.doesNotMatch(marker, /allowed-skips:|continue-on-error:|nonblocking/);
});

test('release-please opens release PRs with the cw-release-helper-public app token and a read-only GITHUB_TOKEN', () => {
  const writer = readWorkflow('release-please.yaml');
  assert.match(writer, /doppler-token: \$\{\{ secrets\.DOPPLER_RELEASE_HELPER_TOKEN \}\}/);
  assert.match(writer, /uses: actions\/create-github-app-token@[0-9a-f]{40}/);
  assert.match(writer, /token: \$\{\{ steps\.app-token\.outputs\.token \}\}/);
  assert.match(writer, /permissions:\n      contents: read\b/);
  assert.doesNotMatch(writer, /github\.token|^      (?:contents|pull-requests): write$|ORG_RENOVATE/m);
});
