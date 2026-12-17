# Release acceptance

See [Acceptance testing](../../ACCEPTANCE_TESTING.md) for local commands, naming, sweep safety, and non-blocking acceptance layout.

The `Tests` workflow validates every PR when opened, updated, or reopened. Its `PR validation` job requires compilation, lint, module consistency, unit tests, documentation generation, snapshot builds, title validation, and workflow tests. These jobs run without QA credentials.

Release Please uses the `cw-release-helper-public` GitHub App to push `release-please--branches--main`. Each push starts a separate **Release acceptance** run at the pushed commit. It looks for an open PR from that branch in this repository into `main` with the same head SHA. Release Please can push before opening the PR, so the lookup retries for up to 31 seconds of waits. A missing or stale candidate stops before QA.

On the release branch’s **Release acceptance** run, check the commit SHA, click **Review deployments**, and approve **QA**. The QA environment requires a reviewer from `cloud-platform-api-team`. PR validation and release acceptance can run concurrently.

During rollout, allow the release App to create and update `release-please--branches--main` and activate ruleset 28027057. Once acceptance runs on pushes, remove the `refs/pull/*/merge` allowance from QA and keep only the release branch. This prevents other PR workflows from requesting QA credentials.

All eight suites run for each eligible release commit, including changes that only update the release manifest. Each suite holds its `acceptance-test-<suite>` lock through the sweep and both test jobs. After the sweep, the blocking and non-blocking tests can run in parallel. Reviewers can approve QA jobs already waiting in the same run together. Jobs reaching QA later can prompt again.

Each QA job verifies the PR still points to the pushed SHA before checkout and before its resource command. Reject pending deployments for superseded revisions to clear their suite queues. Commands already running finish their cleanup. The `Release acceptance` result requires successful PR selection and blocking acceptance across the entire matrix.

## Telemetry Relay

Before enabling the suite for a release, confirm the shared QA token can list and manage Telemetry Relay endpoints and pipelines. The sweep is required even while the live tests are non-blocking. It deletes only old `tf-acc-tc-` test slugs with a random suffix, waits for each lab pipeline to disappear and skips endpoints still in use.

The connector test checks that `logs-events` is active on a single cluster in `US-LAB-01A` and pins the pipeline to that zone. Coordinate cluster changes with CKS acceptance. The HTTPS destination is a reserved test address. The test checks connector provisioning and cleanup, not delivery. S3 creation stores fixture keys. Replacing those keys would probe AWS and is covered locally with a simulated denial.

For connector failures, share the failing subtest, slug and sanitized log with the Telemetry Relay team in `#wg-telemetry-relay`.

## Non-blocking acceptance

Non-blocking acceptance tests exercise scenarios that do not currently gate merges or releases. Maintainers review their actual results and move suitable cases into required acceptance coverage.

`make testacc-nonblocking` enables the `nonblocking` build tag, selects `TestNonBlockingAcceptance`, and saves Go JSON for a step summary. Normal tests need no exclusion filter. Test bodies stay in their original files as lowercase helpers; only the runner lives in a tagged file. The summary lists each package, scenario, and result. A passing case gets a reminder to review it for required acceptance coverage. A suite with no group passes with no tests to run.

The non-blocking job uses job-level `continue-on-error: true`. It posts its real outcome as a separate `Non-blocking acceptance (<suite>)` check through the Checks API. Keep that check informational in branch protection. Normal tests and sweeps remain blocking. `Release acceptance` doesn't directly depend on the non-blocking job.

Blocking CI also compiles the tagged tests without running them, and lint includes the tagged runner. See the [hosted verification procedure](../../ACCEPTANCE_TESTING.md#confirm-behavior-on-a-throwaway-pr).

## Publication

Release Please uses the `release` environment’s `DOPPLER_RELEASE_HELPER_TOKEN` to fetch credentials for the `cw-release-helper-public` App and manage release PRs. On a push to `main`, the `Release` workflow identifies the merged release PR and requires both jobs below to succeed for its exact head SHA.

- `PR validation` in that PR’s `Tests` workflow.
- `Release acceptance for PR #<number>` in the push workflow on `release-please--branches--main`.

It then checks that the merged commit’s tree matches the tested head. Keep the release PR open until both runs pass. An early merge can close the PR while QA is waiting for approval. Missing, skipped, canceled, or failed results block publication. When rolling out these workflows, Release Please must update an existing release PR to a new commit to produce both results.

Publication checks out that exact merge commit, reads the version and notes there, and refuses to move an existing tag. GoReleaser builds and signs a draft release; the workflow publishes it and marks the PR tagged only after successful completion, then refreshes release-please to pick up any later changes on `main`. Retrying a completed release leaves its assets unchanged.

To recover an interrupted publication, manually run `Release` on `main` with the merged release PR number. Recovery uses the same acceptance gate. It cannot repair QA phases that failed their freshness guards because the PR was already closed; that case requires a new open candidate. In a repair PR, revert the blocked release commit's manifest and changelog updates while retaining the provider changes. After merging that repair, remove `autorelease: pending` from the blocked release PR and manually run `Release Please` on `main`. It can then propose that still-unreleased version again, and the new PR must pass full QA before merging. Historical releases without the new release acceptance check also cannot use this recovery path.

Run the secret-free workflow fixtures locally with:

```sh
node --test .github/acceptance-tests/*.test.mjs .github/release/*.test.mjs
```
