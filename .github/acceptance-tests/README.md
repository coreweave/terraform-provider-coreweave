# Release acceptance

See [Acceptance testing](../../ACCEPTANCE_TESTING.md) for local commands, naming, sweep safety, and non-blocking acceptance layout.

The `Tests` workflow validates every PR when opened, updated, or reopened. Its `PR validation` job requires compilation, lint, module consistency, unit tests, documentation generation, snapshot builds, title validation, and workflow tests. These jobs run without QA credentials.

Release Please uses the `cw-release-helper-public` GitHub App to push `release-please--branches--main`. Each push starts a separate **Release acceptance** run at the pushed commit. It looks for an open PR from that branch in this repository into `main` with the same head SHA. Release Please can push before opening the PR, so the lookup retries for up to 31 seconds of waits. A missing or stale candidate stops before QA.

On the release branch’s **Release acceptance** run, check the commit SHA, click **Review deployments**, and approve **QA**. The QA environment requires a reviewer from `cloud-platform-api-team`. PR validation and release acceptance can run concurrently.

During rollout, allow the release App to create and update `release-please--branches--main` and activate ruleset 28027057. Once acceptance runs on pushes, remove the `refs/pull/*/merge` allowance from QA and keep only the release branch. This prevents other PR workflows from requesting QA credentials.

All seven suites run for each eligible release commit, including changes that only update the release manifest. Each suite holds its `acceptance-test-<suite>` lock through the sweep and both test jobs. After the sweep, the blocking and non-blocking tests can run in parallel. Reviewers can approve QA jobs already waiting in the same run together. Jobs reaching QA later can prompt again.

Each QA job verifies the PR still points to the pushed SHA before checkout and before its resource command. Reject pending deployments for superseded revisions to clear their suite queues. Commands already running finish their cleanup. The `Release acceptance` result requires successful PR selection and blocking acceptance across the entire matrix.

## Manual runs

Because selection only fires for the release PR, and the release PR is created from changes already on `main`, a suite is never exercised against code that is still in review. `Acceptance (manual)` closes that gap.

Run it from the Actions tab, or:

```sh
gh workflow run acceptance-manual.yaml --ref <branch> -f suite=observability
gh workflow run acceptance-manual.yaml --ref <branch> -f suite=observability -f run=TestForwardingEndpointHTTPS
```

It is `workflow_dispatch` only. Dispatch requires write access and can only select a ref that exists in this repository, so a fork's pull request branch cannot reach it — which matters because this repository is public. The workflow must exist on the default branch before it appears; dispatching a ref runs that ref's copy.

It does not reuse `acceptance-test.yaml`. That workflow's freshness guard requires a `pull_request` event and rejects every other event, which `current-pr.test.mjs` pins; routing a dispatch through it would mean weakening that guard.

Credentials come from the `QA` environment, with the suite carrying its own secret — `COREWEAVE_OBSERVABILITY_API_TOKEN` — the way object_storage already carries `COREWEAVE_OBJS_API_TOKEN`.

That token must belong to an organization whose registered clusters are **lab-only**. This is what makes the pipeline suites safe to run: a pipeline creates one connector per source Kafka cluster holding the stream's topics, so an organization with a production cluster footprint would provision real connectors in a production zone.

The organization that satisfies this is **`q8e412`**, the Telemetry Relay QA testing organization. It exists for this purpose and has only lab-only clusters registered, and `COREWEAVE_OBSERVABILITY_API_TOKEN` is minted for it. A local run should use a token from `q8e412` as well: the suites generate slugs prefixed `test-acc-`, and the sweeper deletes every endpoint and pipeline carrying that prefix in whatever organization the token belongs to, so a token for a shared organization sweeps that organization's test resources too. A local run holds no `acceptance-test-<suite>` lock, so check for an in-flight manual or release run before starting one.

Because this shares the `QA` environment with release acceptance, a dispatched branch can read that environment's other secrets. Dispatch requires write access, and that is the control being relied on.

### Token rotation

`COREWEAVE_OBSERVABILITY_API_TOKEN` expires **2027-10-01**. Rotate it before then: mint a replacement in the QA console for the same organization (`q8e412`) and overwrite the secret in the `QA` environment. Nothing else changes, and no workflow edit is needed.

An expired token does not fail loudly in a way that points at the cause — the suites fail on `401` responses from the first API call, which reads as a broken test rather than a lapsed credential. If a previously green suite starts failing wholesale on authentication, check the expiry first.

To confirm an organization is lab-only before trusting it, list its streams and check every `zones_active` entry:

```sh
curl -s -X POST "$COREWEAVE_API_ENDPOINT/coreweave.telemetryrelay.svc.cluster.v1beta1.TelemetryRelayService/ListStreams" \
  -H "Authorization: Bearer $COREWEAVE_API_TOKEN" \
  -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' -d '{}'
```

The `Connect-Protocol-Version` header is required. Without it the request 404s, and the 404 is reported as `TELEMETRYRELAY_ENDPOINT_NOT_FOUND`, which reads like a missing forwarding endpoint rather than a missing route.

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
