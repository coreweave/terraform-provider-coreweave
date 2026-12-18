# Acceptance testing

Use this guide to run quality assurance (QA) acceptance tests, clean up test resources, and maintain required and non-blocking acceptance coverage. The [release acceptance guide](.github/acceptance-tests/README.md) explains release selection and publication.

## Manual release runs

During a hosted QA outage, check the release verifier on the candidate and coordinate with the release owner. Local results cannot satisfy a required GitHub check. When local verification is in effect, keep the release PR open and record the exact SHA, tree, sweep, required and non-blocking results before merging. A refreshed head needs a fresh run.

Use Node 24.24.0 or newer, GNU Make, authenticated GitHub CLI, the approved QA network and a dedicated, clean worktree of the reviewed release head. Keep the helper in a separate checkout if the candidate predates it. Activate the candidate's pinned Go and Terraform on PATH. Use an approved credential source to export `COREWEAVE_API_ENDPOINT`, `TEST_ACC_QA_ENDPOINT`, `COREWEAVE_API_TOKEN`, `TEST_ACC_SWEEP_ORGANIZATION_ID` and `TEST_ACC_SWEEP_PRINCIPAL_ID`. Obtain the expected QA endpoint (HTTPS origin without a trailing slash) and IDs independently from the QA owner. Keep credentials and run evidence outside the checkout.

```sh
# Start in the checkout containing the helper. Set PR to the release PR number.
helper="$PWD/.github/acceptance-tests/manual.mjs"
git fetch origin "pull/$PR/head"
git worktree add --detach "../release-$PR" FETCH_HEAD
cd "../release-$PR"
git rev-parse HEAD 'HEAD^{tree}'
suite=caller_identity
node "$helper" "$PR" "$suite"
node "$helper" "$PR" "$suite" preview
```

The default command checks the clean revision, current release PR, inclusion of current main, tools and QA identity. It verifies the QA API origin and pins staging S3, rejects conflicting endpoints and excludes HotLoad. Preview runs the suite's dry-run sweeper. Check the printed private log directory. No local command acquires the hosted suite lock.

Resolve storage zone and class support before scheduling any suite. If fixtures must change, update creation, cleanup, workflow and helper settings together before selecting a fresh head. Once PR validation passes on the refreshed head, the release owner should coordinate a pause on merges to main, including automated updates, through the release merge. Restart all suites if the head changes. Reserve exclusive use of the QA org with the team. Verify available quota, permissions, live capacity and cleanup ownership. A successful identity check establishes none of these. Use the eight suites listed below, one at a time. Start with caller identity. Run networking, CKS and Relay separately. Allow for the following fixtures.

- CKS needs two simultaneous clusters and VPCs for shared storage, lab IPAM, IPv4/IPv6 and the pinned Kubernetes version. The helper allows 210 minutes per required package with one worker, based on the hosted worker budgets plus 30 minutes of margin.
- IAM needs organization-scoped service account and policy management. Registry needs namespace and storage headroom, OCI push access and the reserved CI prefix.
- Storage creates and sweeps buckets only in `US-LAB-01A`. Verify bucket slots, temporary S3 credentials, `s3:ListAllMyBuckets`, access to `tf-acc-objs-*` buckets and org policy permissions. Confirm that lifecycle rules can target `STANDARD_IA`. The bucket settings test also requires the `BucketArchive` and `BucketCapacityCap` org entitlements. An access policy cannot grant these features. Policy cleanup has no age guard.
- Verify inference claim and deployment parameters, managed capacity for two instances, gateway and deployment headroom, model access and compatible runtimes. Review inference cleanup across all zones. Its sweepers match by prefix and age across the org.
- Verify the Relay lab stream prerequisites in the release guide before the non-blocking run. Allow 115 minutes. Keep the required sweep and normal tests separate from live Relay outcomes.

Only run `sweep` after reviewing the preview and confirming every matching resource is disposable. It **deletes** matching resources. The helper sets a four-hour minimum age where supported. If a run might still own a match, stop and coordinate. See [Naming and cleanup](#naming-and-cleanup).

```sh
node "$helper" "$PR" "$suite" sweep
```

After a successful sweep, run each phase separately. Both can create and delete real resources.

```sh
node "$helper" "$PR" "$suite" required
node "$helper" "$PR" "$suite" nonblocking
```

The helper disables Go result caching and prints a new private directory per invocation. Check `manifest.json` for the tested tree, versions, UTC times, arguments and exit status. An incomplete manifest requires investigation. Monitor the numbered logs and retain sanitized results before temporary files expire. Review skips, missing cases and teardown. A suite without a tagged runner has no non-blocking coverage. Record it as N/A. Treat interrupted or incomplete results as unknown. After timeout or interruption, assume destroy did not run and reconcile by ID. Stop on any sweep or required failure, reconcile leftovers against the starting inventory, and retry on the same head. Record non-blocking failures separately. Recheck PR validation, head and prospective merge tree before merging.

### Local storage validation

To test a committed change before opening a PR, use the same tool and credential setup in a clean worktree. The local mode checks both the QA org and principal, uses staging S3 and refuses destructive sweeps. It skips release PR checks, so these results cannot serve as release evidence.

```sh
helper=.github/acceptance-tests/manual.mjs
node "$helper" local object_storage check
node "$helper" local object_storage preview
# Review the private preview log and confirm exclusive use before running live tests.
node "$helper" local object_storage required
```

The required tests create and destroy real lab buckets, policies and access keys. The bucket test checks the replacement plan for a different zone without applying it. It applies a name replacement and verifies import in the lab. Confirm the inventory returns to baseline after the run.

## Running acceptance tests

Install the Go and Terraform versions from [.config/mise.toml](.config/mise.toml). Configure `COREWEAVE_API_ENDPOINT` and `COREWEAVE_API_TOKEN` for the designated QA organization through your approved credential setup. Continuous integration (CI) obtains these from the `QA` environment. Object storage uses the same API endpoint and token. For local object-storage tests, also set `COREWEAVE_S3_ENDPOINT=https://cwobject-staging.com` to send S3 requests to QA, as CI does. Don't rely on the unit-test endpoint defaults for a live run.

Run one suite or a space-separated list:

```sh
make testacc SUITES=cks TEST_ACC_PARALLEL=3 TEST_ACC_TIMEOUT=60m
make testacc SUITES='caller_identity networking'
```

`make testacc` sets `TF_ACC=1`. Non-blocking acceptance runners are excluded by their build tag. Without `SUITES`, it runs `caller_identity`, `cks`, `networking`, `object_storage`, `inference`, `container_registry`, `iam`, and `observability`, in that order. Local commands don't acquire the GitHub suite lock.

The default timeout is `45m` per package. Set `TEST_ACC_TIMEOUT` to override it. Set `TEST_ACC_PARALLEL` to control Go's `-parallel` limit. When `TEST_ACC_PARALLEL` is unset, Go uses its default parallelism.

CI gives required and non-blocking CoreWeave Kubernetes Service (CKS) tests a `60m` timeout. Required CKS acceptance uses parallelism `3`; non-blocking CKS acceptance uses `1` to limit concurrent cluster load. Other suites use the Makefile defaults. The [HotLoad acceptance instructions](README.md#hotload-acceptance-tests) describe the separate HotLoad opt-in.

Container registry also requires `COREWEAVE_CONTAINER_REGISTRY_TEST_ZONE` and `COREWEAVE_CONTAINER_REGISTRY_TEST_PREFIX`. CI uses `US-LAB-01A` and defaults to `q-tfacc-cr-`. The prefix must end in `tfacc-cr-` and meet the validation in its sweeper. Inference CI sets `INFR_ZONE=RNO2A` and `INFR_INSTANCE_ID=gd-1xgh200`.

Run ordinary unit tests with `TF_ACC` unset:

```sh
unset TF_ACC
make test
```

`make test`, `go test ./...`, and ordinary acceptance commands need no exclusion filter. They don't enable the `nonblocking` build tag. For example:

```sh
TF_ACC=1 go test ./coreweave/cks -parallel=3 -timeout=60m
```

## Naming and cleanup

Use the suite's existing name generator and a random suffix. The general acceptance prefix is `test-acc-`. CKS cluster and VPC names must be at most 30 characters, including the prefix and suffix. Object storage and container registry use different prefixes required by their existing tests.

| Resource | Sweeper prefix |
| --- | --- |
| CKS cluster | `test-acc-` |
| CKS VPC | `test-acc-cks-vpc-` |
| Networking VPC | `test-acc-vpc-` |
| Inference | `test-acc-inf-` |
| Object storage | `tf-acc-objs-` |
| Container registry | Configured prefix, `q-tfacc-cr-` in CI by default |
| IAM service account | `tf-acc-sa-` |
| IAM access policy | `tf-acc-ap-` |
| Telemetry Relay endpoints and pipelines | `tf-acc-tc-` |

Telemetry Relay live cases run in the non-blocking release job. The [lab prerequisites](.github/acceptance-tests/README.md#telemetry-relay) also apply to cleanup.

Caller identity creates no resources and registers no sweeper. IAM resources are organization-scoped and do not use a zone. CKS, networking, caller identity, object storage, and container registry share `US-LAB-01A` under separate suite locks. Inference uses `RNO2A`.

The repository prefix test compares prefixes only among sweepers that delete the same resource type. CKS clusters can use `test-acc-` because the VPC and inference sweepers delete different resource types. CKS and networking VPC sweepers use distinct, non-overlapping prefixes. No same-type overlap exceptions are needed. Registry prefix overrides still need review for isolation.

Acceptance harness cleanup runs for each test. Sweepers remove leftovers from earlier runs. Preview a sweep before running it:

```sh
make testacc-sweep SUITES=cks SWEEP_DRY_RUN=true
make testacc-sweep SUITES=cks
```

`TEST_ACC_SWEEP_ZONE` defaults to `US-LAB-01A`. Use the suite's zone for other suites. Sweep parallelism defaults to `4` and the command timeout to `45m`. Override them with `TEST_ACC_SWEEP_PARALLEL` and `TEST_ACC_SWEEP_TIMEOUT`. CI gives the inference sweep `105m`.

Sweepers skip resources younger than `TEST_ACC_SWEEP_MIN_AGE`, which defaults to `2h`. Set a positive Go duration, such as `3h`, to increase it. The default exceeds the current suite timeouts. Sweepers log every age-based skip. When an API supports a timestamp, sweepers also skip resources with a missing or invalid timestamp. Dry runs apply the same guard.

The guard covers clusters, VPCs, registry namespaces, buckets, inference deployments, capacity claims, gateways, IAM service accounts, IAM access policies, and Telemetry Relay endpoints and pipelines. Object-storage organization access policies expose no creation timestamp. Their sweeper retains its existing prefix-only behavior. It can't protect a local policy test by age.

Local and manual runs share QA resources with CI but have no CI lock. The age guard protects recent resources, not all active runs. A long local run can outlive it.

Coordinate shared runs and choose a minimum age longer than the expected run duration. With the `2h` guard, resources left by a failed run remain until they are at least two hours old and a later sweep removes them. QA quota can remain in use for that long, or longer if no sweep runs. Don't lower the threshold to clean up a resource that another run may still use.

## Non-blocking acceptance

Non-blocking acceptance tests exercise scenarios that do not currently gate merges or releases. They run separately and report their actual results. Maintainers review these results and move suitable cases into the required acceptance suite.

Keep each test's body in its original `_test.go` file. Rename its function with a lowercase `test` prefix so Go doesn't discover it as a standalone test. Add `t.Helper()` and a comment explaining how to restore required coverage:

```go
// Runs in the non-blocking acceptance suite.
// To restore required coverage, see ACCEPTANCE_TESTING.md#non-blocking-acceptance.
func testClusterLifecycle(t *testing.T) {
  t.Helper()
  // Keep the existing test configuration and assertions here.
}
```

Each package with non-blocking acceptance tests defines exactly one `TestNonBlockingAcceptance` in `nonblocking_acceptance_test.go`. Put `//go:build nonblocking` at the top, followed by a blank line. Build tags apply to whole files, so only the runner needs this tag. Give every subtest a descriptive string-literal name in lowercase snake_case, matching `^[a-z][a-z0-9_]*$`. Keep an inline callback that records the marker and calls the original test body:

```go
//go:build nonblocking

package cks_test

import (
  "testing"

  "github.com/coreweave/terraform-provider-coreweave/internal/testutil"
)

func TestNonBlockingAcceptance(t *testing.T) {
  t.Run("cluster_lifecycle", func(t *testing.T) {
    testutil.NonBlockingAcceptance(t)
    testClusterLifecycle(t)
  })
}
```

These examples show the layout. Supply the configuration and assertions for the scenario.

The helper calls `t.Helper()`, records `t.Attr("acceptance_mode", "nonblocking")`, and logs the execution mode. It doesn't skip the test or hide a failure. Keep the assertions for the desired behavior.

Don't use `/` in subtest names. Go splits `-run` patterns on `/`. Don't call `t.Parallel()` in a subtest that calls `resource.ParallelTest()`. That helper already calls `t.Parallel()`, and calling it twice panics.

`TestAcceptanceConventions()` parses every `_test.go` file with `go/parser`. It requires the runner to use the `nonblocking` build tag. It rejects any other top-level test name containing `NonBlocking`, nonliteral or malformed subtest names, and subtests without their own marker call. Source-fixture tests cover the checker.

Normal tests still compile the untagged test bodies. The lint configuration enables the `nonblocking` tag so lint also sees the runner and its calls to those bodies. Blocking CI compiles the tagged tests without running them, with `TF_ACC` unset:

```sh
unset TF_ACC
go test -tags=nonblocking -run '^$' ./...
```

Run the non-blocking group separately:

```sh
make testacc-nonblocking SUITES=cks TEST_ACC_PARALLEL=1 TEST_ACC_TIMEOUT=60m
```

The target requires Bash and Node.js. It sets `TF_ACC=1`, adds `-tags=nonblocking`, selects `^TestNonBlockingAcceptance$`, and streams readable test output while saving Go JSON to `.test-results/nonblocking-acceptance/[SUITE].json`, where `[SUITE]` is the suite name. It disables Go result caching with `-count=1`. To change the output directory, override `NONBLOCKING_RESULTS_DIR`. It retains failure status while running every selected suite. A package without the group reports no tests to run and passes. Unit-level cases in a suite package use the same group and job.

The CI summary identifies each marked case by package and subtest name and shows its result. A pass says: `Passing: review for inclusion in required acceptance tests.` After reviewing the results, restore the body's uppercase `Test` prefix and remove its runner registration and temporary comment. Use a normal test name without `NonBlocking`. The body stays in its original file with its assertions intact. Missing terminal results are `UNKNOWN`, not a pass.

The CKS cluster lifecycle case runs in this suite as `TestNonBlockingAcceptance/cluster_lifecycle`. Its body stays in `resource_cluster_test.go` as `testClusterResource`, including its create, update, and replacement assertions.

## CI behavior

The reusable workflow holds one `acceptance-test-<suite>` lock for the whole run, with `queue: max` and `cancel-in-progress: false`:

1. `sweep` runs first.
2. `test` and `nonblocking` each depend only on `sweep` and can run in parallel.
3. No other job sweeps. The next run's sweep waits for both test jobs to finish.

Before checkout and immediately before its resource command, each job checks that the pull request (PR) is open at the requested head. A stale queued revision fails before using QA resources.

The release-branch push workflow reports `Release acceptance for PR #<number>` after PR selection, sweeps, and blocking tests succeed. The PR workflow reports `PR validation` independently. Publication requires both results for the release PR head.

The non-blocking job has job-level `continue-on-error: true`. It also posts a separate Checks API result named `Non-blocking acceptance (<suite>)` from the real test-command outcome. A failure may show both the `Non-blocking acceptance runner (<suite>)` job and the `Non-blocking acceptance (<suite>)` check. Read the check for the reported result. It remains visible even if Actions hides a tolerated job failure. The caller and the non-blocking job grant `checks: write`. Keep the named check informational in branch protection.

A failed (red) non-blocking acceptance check doesn't fail `acceptance-tests`, `PR validation`, `Release acceptance`, or the overall `Tests` workflow. This keeps the test results visible without blocking publication. Local fixtures check the configuration and reporting code. Use the procedure below to verify hosted behavior after workflow changes.

### Confirm behavior on a throwaway PR

Use a scratch repository with an empty `QA` environment, a required reviewer, and the same release-branch restriction. Open a PR from its `release-please--branches--main` branch into `main`, then push a new commit to exercise both workflows.

1. In the scratch repository, replace sweep and test commands with secret-free stubs before triggering acceptance. Preserve the reusable call, freshness guards, dependencies, and job-level tolerance.
2. Make sweep and normal tests succeed. Make the non-blocking stub emit representative Go `attr` and `fail` JSON, then exit nonzero.
3. Confirm that `Non-blocking acceptance (<suite>)` is failed (red) and the summary lists the scenario as `FAIL`. Confirm that the caller `acceptance-tests`, `PR validation`, and `Release acceptance` all succeed.
4. Replace `[RUN-ID]` with the workflow run ID. Confirm that the release-branch push run succeeds and `gh run watch [RUN-ID] --exit-status` exits zero. Confirm the separate PR run also succeeded on the same head SHA.
5. Repeat with a passing non-blocking test. Confirm a passing (green) check and the reminder to review the case for required acceptance coverage. Repeat with a failing normal test and a failing sweep. Each must fail `Release acceptance` and block publication.
6. Queue two runs for the same suite. Add sleeps to both test stubs. Confirm that those jobs overlap within one run and the second sweep starts only after both earlier test jobs finish.
7. Save the run and check results for review. Close the throwaway PR and discard its temporary changes.

## Pitfalls we have hit

Choose plan-check hooks carefully. The test harness affects when checks run.

### Plan-only steps skip pre-apply checks

The Terraform testing harness skips `ConfigPlanChecks.PreApply` for `PlanOnly` steps. Use `PostApplyPreRefresh` for a plan-only assertion. Despite its name, that hook checks the plan in a plan-only step. See the node-port shrink case in `testClusterResource`.
