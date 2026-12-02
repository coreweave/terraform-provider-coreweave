# Release acceptance

See [Acceptance testing](../../ACCEPTANCE_TESTING.md) for local commands, naming, sweep safety, and non-blocking acceptance layout.

The `Tests` workflow runs for every PR when opened, updated, or reopened. Ordinary PRs, including Renovate dependency updates, run compilation, lint, module consistency, unit tests, documentation generation, snapshot builds, and title validation. They skip acceptance tests.

Every release-please PR from this repository's `release-please--branches--main` branch to `main` runs all acceptance suites: caller identity, CKS, networking, object storage, inference, container registry, and IAM. This tests the accumulated changes even when the release PR itself only updates the manifest and changelog. Changed paths, labels, titles, and commit scopes do not select QA suites.

Selection fetches current PR metadata and requires an open PR at the requested head SHA. A stale rerun, closed PR, incomplete metadata, or lookup failure fails selection. Forks and similarly named branches do not qualify as release candidates.

Release Please creates and updates PRs with the `cw-release-helper-public` GitHub App, so `Tests` starts automatically on each release PR revision. Acceptance jobs use the `QA` environment, which requires approval from `cloud-platform-api-team`. Its branch rules allow `release-please--branches--main` and `refs/pull/*/merge`, since `pull_request` runs use the merge ref. On the release PR's `Tests` run, click **Review deployments** and approve `QA` to start the full seven-suite acceptance matrix. Each revision needs a new approval. Only the App can push `release-please--branches--main` (ruleset 28027057).

After approval, acceptance waits for compilation, lint, module consistency, and unit tests. Snapshot builds and documentation generation remain parallel.

Each suite holds its shared `acceptance-test-<suite>` lock; queued arrivals do not cancel running sweeps or tests. The `sweep` job runs first. The normal `test` job and the `nonblocking` job then run in parallel, each depending only on `sweep`. No other job runs a sweep. The lock stays held until both test jobs finish.

Before checkout and each resource command, QA verifies that the PR is still open at the requested revision. Started commands finish their cleanup; outdated queued commands fail before using resources.

The stable `PR validation` check uses `alls-green` to aggregate hosted checks and the acceptance matrix. It permits the acceptance skip only for ordinary PRs. The separate `Release acceptance` check runs only for a release candidate and requires successful full acceptance and `PR validation`, with no permitted skips.

## Non-blocking acceptance

Non-blocking acceptance tests exercise scenarios that do not currently gate merges or releases. Maintainers review their actual results and move suitable cases into required acceptance coverage.

`make testacc-nonblocking` enables the `nonblocking` build tag, selects `TestNonBlockingAcceptance`, and saves Go JSON for a step summary. Normal tests need no exclusion filter. Test bodies stay in their original files as lowercase helpers; only the runner lives in a tagged file. The summary lists each package, scenario, and result. A passing case gets a reminder to review it for required acceptance coverage. A suite with no group passes with no tests to run.

The non-blocking job uses job-level `continue-on-error: true`. It posts its real outcome as a separate `Non-blocking acceptance (<suite>)` check through the Checks API. Keep that check informational in branch protection. Normal tests and sweeps remain blocking. `Release acceptance` doesn't directly depend on the non-blocking job.

Non-blocking test failures do not fail `acceptance-tests`, `PR validation`, `Release acceptance`, or the overall `Tests` workflow. Publication can proceed because it waits on that workflow with `gh run watch --exit-status`. Follow the [throwaway-PR verification steps](../../ACCEPTANCE_TESTING.md#confirm-behavior-on-a-throwaway-pr) after changing this behavior. Blocking CI also compiles the tagged tests without running them, and lint includes the tagged runner.

## Publication

Release Please only manages release PRs; it does not create tags or GitHub releases. It authenticates as `cw-release-helper-public`, whose key it reads from Doppler at runtime with the `release` environment's `DOPPLER_RELEASE_HELPER_TOKEN`; the `QA` environment approval described above gates acceptance. Renovate continues to use its existing App credentials, so routine dependency PRs run their fast checks automatically. QA suites continue to use the existing `QA` environment and credentials.

On a push to `main`, `Release` looks for a release PR merged at the pushed commit. When it finds one, it verifies the PR's identity and waits for the candidate's `Tests` run using `gh run watch`. It requires that run's `Release acceptance` job to succeed, then verifies that the merged commit's tree matches the tested PR head. Missing, failed, skipped, canceled, or stale validation blocks publication. The workflow cannot prevent an early merge when required-check settings are absent. Keep the release PR open until `Release acceptance` succeeds so queued QA phases can pass their freshness guards. Commands already running may finish after merge; publication still waits for full successful validation of the identical candidate tree.

Publication checks out that exact merge commit, reads the version and notes there, and refuses to move an existing tag. GoReleaser builds and signs a draft release; the workflow publishes it and marks the PR tagged only after successful completion, then refreshes release-please to pick up any later changes on `main`. Retrying a completed release leaves its assets unchanged.

To recover an interrupted publication, manually run `Release` on `main` with the merged release PR number. Recovery uses the same acceptance gate. It cannot repair QA phases that failed their freshness guards because the PR was already closed; that case requires a new open candidate. In a repair PR, revert the blocked release commit's manifest and changelog updates while retaining the provider changes. After merging that repair, remove `autorelease: pending` from the blocked release PR and manually run `Release Please` on `main`. It can then propose that still-unreleased version again, and the new PR must pass full QA before merging. Historical releases without the new release acceptance check also cannot use this recovery path.

Run the secret-free workflow fixtures locally with:

```sh
node --test .github/acceptance-tests/*.test.mjs .github/release/*.test.mjs
```
