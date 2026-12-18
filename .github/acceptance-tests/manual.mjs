import { execFileSync, spawnSync } from 'node:child_process';
import { closeSync, mkdtempSync, openSync, readFileSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const repo = 'coreweave/terraform-provider-coreweave';
const s3 = 'https://cwobject-staging.com';
const lab = 'US-LAB-01A';
const suites = ['caller_identity', 'cks', 'networking', 'iam', 'container_registry', 'object_storage', 'inference', 'observability'];

function check(condition, message) {
  if (!condition) throw new Error(message);
}

export function plan([pr, suite, mode = 'check', ...extra], env) {
  const local = pr === 'local' && suite === 'object_storage' && ['check', 'preview', 'required'].includes(mode);
  check((local || /^[1-9][0-9]*$/.test(pr)) && suites.includes(suite) && !extra.length &&
    ['check', 'preview', 'sweep', 'required', 'nonblocking'].includes(mode),
    'Usage: node manual.mjs PR SUITE [check|preview|sweep|required|nonblocking] or local object_storage [check|preview|required]');
  const api = env.COREWEAVE_API_ENDPOINT;
  check(/^https:\/\/(?:[a-z0-9-]+\.)+coreweave\.com$/.test(api) &&
    api !== 'https://api.coreweave.com' && api === env.TEST_ACC_QA_ENDPOINT,
    'Set COREWEAVE_API_ENDPOINT to the independently configured TEST_ACC_QA_ENDPOINT.');
  const inference = suite === 'inference';
  const zone = inference ? 'RNO2A' : lab;
  const settings = {
    COREWEAVE_API_ENDPOINT: api, COREWEAVE_S3_ENDPOINT: s3,
    TEST_ACC_SWEEP_ZONE: zone, TEST_ACC_SWEEP_MIN_AGE: '4h',
    TEST_ACC_SWEEP_PARALLEL: '1', TEST_ACC_SWEEP_TIMEOUT: inference ? '105m' : '45m',
    // Allow the hosted worker budget (3 × 60m or 4 × 45m) plus 30m for serial execution.
    TEST_ACC_PARALLEL: '1', TEST_ACC_TIMEOUT: mode === 'nonblocking' ? '60m' : '210m',
    GOFLAGS: '-count=1', GOWORK: 'off', TF_IN_AUTOMATION: '1',
  };
  if (suite === 'container_registry') {
    settings.COREWEAVE_CONTAINER_REGISTRY_TEST_ZONE = lab;
    settings.COREWEAVE_CONTAINER_REGISTRY_TEST_PREFIX = 'q-tfacc-cr-';
  }
  if (inference) Object.assign(settings, { INFR_ZONE: zone, INFR_INSTANCE_ID: 'gd-1xgh200' });
  if (suite === 'observability' && mode === 'nonblocking') settings.TEST_ACC_TIMEOUT = '115m';
  for (const [key, value] of Object.entries(settings)) {
    if (/^(COREWEAVE_|INFR_)/.test(key)) check(!env[key] || env[key] === value, 'Conflicting ' + key);
  }
  check(!env.INFR_HOTLOAD_ACCEPTANCE, 'Unset INFR_HOTLOAD_ACCEPTANCE for release tests.');
  const commands = [];
  if (mode === 'preview' || mode === 'sweep') {
    commands.push(['testacc-sweep', 'SUITES=' + suite, 'SWEEP_DRY_RUN=' + (mode === 'preview')]);
  } else if (mode !== 'check') {
    commands.push([mode === 'required' ? 'testacc' : 'testacc-nonblocking', 'SUITES=' + suite]);
  }
  return { pr, suite, mode, settings, commands };
}

export function verifyRelease(pr, sha, mainIncluded) {
  check(pr.state === 'open' && pr.base.ref === 'main' && pr.head.ref === 'release-please--branches--main' &&
    pr.head.repo?.full_name === repo && pr.head.sha === sha, 'Expected the current open release PR head.');
  check(mainIncluded, 'Candidate is behind main. Wait for Release Please to refresh the PR.');
}

export async function verifyQA(env, request = fetch) {
  const token = env.COREWEAVE_API_TOKEN;
  const org = env.TEST_ACC_SWEEP_ORGANIZATION_ID;
  const principal = env.TEST_ACC_SWEEP_PRINCIPAL_ID;
  check(token && org && principal, 'Set the QA API token and expected sweep organization and principal IDs.');
  const response = await request(env.COREWEAVE_API_ENDPOINT + '/v1beta1/auth/whoami', {
    headers: { Authorization: 'Bearer ' + token }, redirect: 'error', signal: AbortSignal.timeout(15000),
  });
  check(response.ok, 'QA identity lookup failed (HTTP ' + response.status + ').');
  const identity = (await response.json()).principal;
  check(identity?.orgUid === org && identity.uid === principal, 'Unexpected QA organization or principal.');
}

// Keep inherited Make, Terraform, Go and unrelated credential settings out of the test process.
function environment(keys) {
  return Object.fromEntries(keys.filter(key => process.env[key]).map(key => [key, process.env[key]]));
}

async function main() {
  const { pr, suite, mode, settings, commands } = plan(process.argv.slice(2), process.env);
  const [major, minor] = process.versions.node.split('.').map(Number);
  check(major > 24 || (major === 24 && minor >= 24), 'Use Node 24.24.0 or newer.');
  const base = environment(['HOME', 'PATH', 'TMPDIR', 'USER', 'LANG', 'SSL_CERT_FILE', 'SSL_CERT_DIR']);
  const ghEnv = { ...base, ...environment(['GH_TOKEN', 'GITHUB_TOKEN', 'GH_CONFIG_DIR', 'XDG_CONFIG_HOME']) };
  const read = (bin, ...args) => execFileSync(bin, args, { encoding: 'utf8',
    env: bin === 'gh' ? ghEnv : base }).trim();
  const sha = read('git', 'rev-parse', 'HEAD');
  function current() {
    check(!read('git', 'rev-parse', '--show-prefix') && read('git', 'rev-parse', 'HEAD') === sha &&
      !read('git', 'status', '--porcelain', '--ignored'), 'Use a clean, dedicated worktree at its root.');
    if (pr === 'local') return;
    const pull = JSON.parse(read('gh', 'api', '--hostname', 'github.com', 'repos/' + repo + '/pulls/' + pr));
    const tip = read('gh', 'api', '--hostname', 'github.com', 'repos/' + repo + '/commits/main', '--jq', '.sha');
    verifyRelease(pull, sha, /^[a-f0-9]{40}$/.test(tip) &&
      spawnSync('git', ['merge-base', '--is-ancestor', tip, sha], { env: base }).status === 0);
  }
  current();
  const pins = readFileSync('.config/mise.toml', 'utf8');
  const go = read('go', 'env', 'GOVERSION');
  const terraform = JSON.parse(read('terraform', 'version', '-json')).terraform_version;
  check(go === 'go' + pins.match(/^go = "([^"]+)"/m)?.[1], 'Use the pinned Go version.');
  check(terraform === pins.match(/^terraform = "([^"]+)"/m)?.[1],
    'Use the pinned Terraform version.');
  const make = read('make', '--version').split('\n')[0];
  check(make.includes('GNU Make'), 'Use GNU Make.');
  const env = { ...base, ...settings, ...environment(['COREWEAVE_API_TOKEN',
    'TEST_ACC_SWEEP_ORGANIZATION_ID', 'TEST_ACC_SWEEP_PRINCIPAL_ID']) };
  console.log(pr === 'local' ? 'Local validation only' : 'Release PR ' + pr, sha, suite, mode, settings);
  if (mode === 'check') {
    await verifyQA(env);
    console.log('Identity and revision verified. Check quotas, fixtures and exclusive access before running.');
    return;
  }
  const dir = mkdtempSync('/tmp/terraform-acceptance-' + sha + '-' + suite + '-' + mode + '-');
  console.log('Private results in', dir);
  const manifest = {
    pr, sha, tree: read('git', 'rev-parse', 'HEAD^{tree}'), suite, mode, settings,
    helperSha256: createHash('sha256').update(readFileSync(import.meta.filename)).digest('hex'),
    versions: { go, terraform, make, node: process.version },
    commands: commands.map(args => ({ args })), complete: false,
  };
  const save = () => writeFileSync(dir + '/manifest.json', JSON.stringify(manifest, null, 2), { mode: 0o600 });
  save();
  for (const [index, command] of manifest.commands.entries()) {
    current();
    await verifyQA(env);
    command.start = new Date().toISOString();
    save();
    const log = openSync(dir + '/' + index + '.log', 'wx', 0o600);
    const result = spawnSync('make', command.args, { env: { ...env, NONBLOCKING_RESULTS_DIR: dir },
      stdio: ['ignore', log, log] });
    closeSync(log);
    Object.assign(command, { end: new Date().toISOString(), status: result.status, signal: result.signal });
    save();
    check(result.status === 0, 'Command failed or interrupted. Inspect private logs and reconcile resources.');
  }
  current();
  manifest.complete = true;
  save();
  console.log('Command completed. Review skips, teardown and any missing results before recording coverage.');
}

check(typeof import.meta.main === 'boolean', 'Use Node 24.24.0 or newer.');
if (import.meta.main) {
  main().catch(error => { console.error(error.message); process.exitCode = 1; });
}
