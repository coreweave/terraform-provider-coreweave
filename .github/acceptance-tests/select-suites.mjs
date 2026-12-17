import { setTimeout as sleep } from 'node:timers/promises';

const releaseBranch = 'release-please--branches--main';
const suites = ['caller_identity', 'cks', 'container_registry', 'iam', 'inference', 'networking', 'object_storage', 'observability'];

export async function resolveReleasePR(github, context, wait = sleep) {
  const { owner, repo } = context.repo;
  const { sha, payload } = context;
  if (context.eventName !== 'push' || context.ref !== `refs/heads/${releaseBranch}` ||
      payload?.deleted !== false || payload.after !== sha || !/^[a-f0-9]{40}$/.test(sha) ||
      sha === '0'.repeat(40) || !owner || !repo) {
    throw new Error('Acceptance requires a push of a commit to the release branch.');
  }

  const repository = `${owner}/${repo}`;
  // Release Please pushes the release commit before opening its PR.
  for (const delay of [0, 1000, 2000, 4000, 8000, 16000]) {
    if (delay) await wait(delay);
    const { data: candidates } = await github.rest.pulls.list({
      owner, repo, state: 'open', base: 'main', head: `${owner}:${releaseBranch}`, per_page: 2,
    });
    if (candidates.length === 0) continue;

    const [pr] = candidates;
    if (candidates.length !== 1 || !Number.isSafeInteger(pr?.number) || pr.number <= 0 ||
        pr.state !== 'open' || pr.base?.ref !== 'main' || pr.base.repo?.full_name !== repository ||
        pr.head?.ref !== releaseBranch || pr.head.repo?.full_name !== repository) {
      throw new Error('Expected one open release PR from this repository into main.');
    }
    if (pr.head.sha === sha) return { number: pr.number, suites };
  }

  throw new Error(`No open release PR at pushed commit ${sha}.`);
}
