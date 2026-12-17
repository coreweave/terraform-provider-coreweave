# Release acceptance

See [Acceptance testing](../../ACCEPTANCE_TESTING.md) for local commands, naming, sweep safety, and non-blocking acceptance layout.

> **Observability suite failing? Post in `#wg-telemetry-relay`** with the failing subtest, the slug and the run log.
>
> Only `TestForwardingPipeline` reaches Kafka Connect, so a connector that never starts or a pipeline stuck in `FORWARDING_PIPELINE_STATE_PENDING` is theirs. Endpoints are database-only records server-side and `CheckEndpoint` runs no connectivity test, so endpoint and stream failures are usually the provider or the API itself.

The `Tests` workflow validates every PR when opened, updated, or reopened. Its `PR validation` job requires compilation, lint, module consistency, unit tests, documentation generation, snapshot builds, title validation, and workflow tests. These jobs run without QA credentials.

Release Please uses the `cw-release-helper-public` GitHub App to push `release-please--branches--main`. Each push starts a separate **Release acceptance** run at the pushed commit. It looks for an open PR from that branch in this repository into `main` with the same head SHA. Release Please can push before opening the PR, so the lookup retries for up to 31 seconds of waits. A missing or stale candidate stops before QA.

On the release branch’s **Release acceptance** run, check the commit SHA, click **Review deployments**, and approve **QA**. The QA environment requires a reviewer from `cloud-platform-api-team`. PR validation and release acceptance can run concurrently.

During rollout, allow the release App to create and update `release-please--branches--main` and activate ruleset 28027057. Once acceptance runs on pushes, remove the `refs/pull/*/merge` allowance from QA and keep only the release branch. This prevents other PR workflows from requesting QA credentials.

All eight suites run for each eligible release commit, including changes that only update the release manifest. Each suite holds its `acceptance-test-<suite>` lock through the sweep and both test jobs. After the sweep, the blocking and non-blocking tests can run in parallel. Reviewers can approve QA jobs already waiting in the same run together. Jobs reaching QA later can prompt again.

Each QA job verifies the PR still points to the pushed SHA before checkout and before its resource command. Reject pending deployments for superseded revisions to clear their suite queues. Commands already running finish their cleanup. The `Release acceptance` result requires successful PR selection and blocking acceptance across the entire matrix.

## Manual runs

`Acceptance (manual)` is dispatch-only. The workflow must be on `main` before GitHub accepts a dispatch. The `QA` environment currently allows only `release-please--branches--main`, so run in-review observability acceptance locally with `./acceptance_tests observability`.

## Credentials

| Where | Token | Organization |
|---|---|---|
| CI | `COREWEAVE_API_TOKEN`, `QA` environment | shared across release suites |
| Local | `COREWEAVE_OBSERVABILITY_API_TOKEN` | Telemetry Relay QA |

Use the dedicated Telemetry Relay QA token for local runs. The sweeper matches endpoint slugs beginning with `tf-acc-tc-` and pipeline slugs that also allow a stream name before that prefix. It operates in the token's organization, so sharing the CI token can sweep resources from an in-flight run.

Either organization must be lab-only with exactly one registered cluster, in `US-LAB-01A`. A pipeline creates one connector per source Kafka cluster holding the stream's topics, so a production footprint would get real connectors in a production zone; no registration at all fails `CreatePipeline`'s precondition. Access is granted rather than self-served — ask in the team's internal channel.

An expired token fails as `401` on the first API call, which reads as a broken test rather than a lapsed credential.

Confirm an organization is lab-only by listing its streams and checking every `zones_active`:

```sh
curl -s -X POST "$COREWEAVE_API_ENDPOINT/coreweave.telemetryrelay.svc.cluster.v1beta1.TelemetryRelayService/ListStreams" \
  -H "Authorization: Bearer $COREWEAVE_OBSERVABILITY_API_TOKEN" \
  -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' -d '{}'
```

`Connect-Protocol-Version` is required. Without it the request 404s and the 404 surfaces as `TELEMETRYRELAY_ENDPOINT_NOT_FOUND`, which reads like a missing forwarding endpoint rather than a missing route.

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
