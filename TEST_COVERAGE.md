# Test coverage inventory

This inventory maps every registered resource, data source and shared client to the tests that protect it.
It records which tests run on every pull request (PR), which need live QA, and what user-visible risk remains.
It supports [CLDAPI-1064](https://coreweave.atlassian.net/browse/CLDAPI-1064), which moves provider behavior into ordinary PR tests and keeps live acceptance for release PRs.

Update the affected rows in the same PR that adds, moves or retires a test.
When a story closes a gap, replace the story link with the tests that now cover it.
Each row uses the Terraform type name from configuration, so you can search for the name you use.
A gap marked "unverified on PRs" says nothing about live coverage.
Check the Live column, and read the live test before retiring it.

## Test types

| Type | Meaning | Runs on |
| --- | --- | --- |
| **TF** | Terraform plans and applies configuration through `terraform-plugin-testing` against a local fake service with dummy credentials. | Every PR |
| **Protocol** | The test calls the provider's protocol-v6 server directly, without the Terraform CLI. | Every PR |
| **Go** | The test calls Go functions directly, such as request builders, state mappers, validators and retry logic. | Every PR |
| **Live** | Terraform runs against deployed QA services and creates real resources. These tests skip unless `TF_ACC` is set. | Release PRs only |

### Test file names

Name a test file by the type of test it holds:

| File name | Test type |
| --- | --- |
| `*_integration_test.go` | TF |
| `*_unit_test.go` | Go and Protocol |
| `*_test.go` with neither suffix | Live |

If a file mixes types, move the TF tests into an `*_integration_test.go` file.
Some older files don't follow this rule yet.
Use it for new files, and rename an older file when you change it.

## Writing a local TF test

Start from one of these worked examples:

* **S3:** `TestObjectStoragePostCreateInvalidRegion` in [`resource_bucket_post_create_integration_test.go`](coreweave/object_storage/resource_bucket_post_create_integration_test.go) applies and destroys a bucket with policy and versioning children.
  It uses the shared `newFakeObjectStorage` fixture in [`fake_object_storage_test.go`](coreweave/object_storage/fake_object_storage_test.go).
  The fixture serves dummy S3 credentials and a stateful subset of the S3 API, records every S3 request, and scripts S3 errors with `failNext`.
  Add an S3 operation to the fixture when a test needs it.
* **Connect:** `TestDeploymentPDLifecycle` in [`deployment_pd_test.go`](coreweave/inference/deployment_pd_test.go) applies, imports and plans an Inference deployment against a local Connect service.

### Timing in local tests

Production code has no shared or global test-only timing setting.
Object Storage and [IAM](coreweave/iam/resource_service_account_integration_test.go) use test-only provider wrappers to adjust timing on individual resources.
Pick the tool by test type:

* **Go tests of polling logic** use `testing/synctest`.
  The code runs with its production delays on a fake clock, so a 5-second wait takes no real time.
  See `TestStateChangeWaitersKeepPolling` in [`resource_inference_deployment_internal_test.go`](coreweave/inference/resource_inference_deployment_internal_test.go) and `TestRunBucketReadbackPhaseProductionConfirmationDelay` in [`s3_convergence_test.go`](coreweave/object_storage/s3_convergence_test.go).
* **TF tests** can't use `testing/synctest`, because Terraform runs as a separate process over loopback HTTP.
  Make the fake answer with the final state on the first read where the test allows it.
  Where a test must go through a wait, use an injection point the resource already has.
  For Object Storage, `localTestProviderFactories` in [`fake_object_storage_test.go`](coreweave/object_storage/fake_object_storage_test.go) wraps the provider and shortens the S3 convergence waits and the bucket polling interval through `WithLocalTestTiming` in [`export_test.go`](coreweave/object_storage/export_test.go).
  Timeouts and the S3 client's own retry backoff are unchanged: the AWS SDK retryer backs off for up to 5 seconds between attempts, so a test that scripts a retryable transport failure can wait that long.

Add a new timing hook to production code only when a concrete TF test can't work without one.
Live tests keep using `provider.TestProtoV6ProviderFactories`.

## Running the PR tests

Run the PR tests with `TF_ACC` unset, as [`ACCEPTANCE_TESTING.md`](ACCEPTANCE_TESTING.md#running-acceptance-tests) documents:

```sh
unset TF_ACC
make test
```

`make test` runs `go test -v -cover -timeout=120s -parallel=10 ./...`.
On every PR, the `test.yml` workflow runs `go test -v -cover ./...` with a 10-minute step limit.
That step doesn't set `-timeout=120s`, so `make test` is the stricter check and new tests must pass both.
Live tests skip with `Acceptance tests skipped unless env 'TF_ACC' set` or a suite-specific message.

Baseline on 2026-12-09 at `d9d95bd`, with no `COREWEAVE_*` variables set:

* All 15 packages passed in 70 seconds of wall time.
* 473 top-level tests passed and 35 skipped as live.
* The slowest packages were `cks` (61s), `sandbox` (47s) and `iam` (41s), all within the 120s per-package limit.

| Package | Time | Statement coverage |
| --- | --- | --- |
| `coreweave/cks` | 61s | 68.5% |
| `coreweave/sandbox` | 47s | 82.9% |
| `coreweave/iam` | 41s | 77.2% |
| `coreweave/container_registry` | 19s | 77.4% |
| `coreweave/object_storage` | 19s | 58.4% |
| `coreweave/inference` | 9s | 51.8% |
| `coreweave/networking` | 8s | 73.6% |
| `coreweave` | 5s | 71.9% |
| `internal/provider` | 3s | 54.9% |
| `coreweave/caller_identity` | 1s | 81.2% |

## Shared provider pieces

| Area | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| Provider configuration (`internal/provider`) | TF: the IAM integration tests set the API endpoint and token in a `provider "coreweave"` block, for example `serviceAccountTestConfig` in [`resource_service_account_integration_test.go`](coreweave/iam/resource_service_account_integration_test.go). The CKS, networking and sandbox integration tests use an empty provider block and read both from the environment. Protocol: `TestCallerIdentityDataSourceRead` in [`data_source_caller_identity_test.go`](coreweave/caller_identity/data_source_caller_identity_test.go) asserts that the user-agent carries the Terraform and provider versions. Go: [`provider_test.go`](internal/provider/provider_test.go) covers `BuildClient` rejecting unusable endpoints and missing tokens, and the default endpoint. [`provider_timeout_test.go`](internal/provider/provider_timeout_test.go) covers timeout resolution. | Every live test configures the provider. | Precedence when HCL and environment both set a value, an explicitly empty environment token, the S3 endpoint from HCL, timeout plumbing to each client and `Configure` diagnostics through Terraform are unverified. [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| API client, raw HTTP and Connect (`coreweave/client.go`, `retry.go`, `loginterceptor.go`) | Go: [`client_test.go`](coreweave/client_test.go) covers authentication, token refresh on raw HTTP and Connect retries, large Connect responses and API error handling. [`retry_unit_test.go`](coreweave/retry_unit_test.go) covers retry classification, deadline budgets, cancellation and response cleanup. [`retry_client_unit_test.go`](coreweave/retry_client_unit_test.go) covers request replay, retry exhaustion and API error details. [`loginterceptor_test.go`](coreweave/loginterceptor_test.go) covers request logging. | Indirect. | No known gap. Endpoint precedence through Terraform belongs to [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| Authentication (`internal/auth`) | Go: [`token_source_test.go`](internal/auth/token_source_test.go) covers static tokens, per-attempt tokens, origin scoping, unusable endpoints and error propagation. [`connect_internal_test.go`](internal/auth/connect_internal_test.go) covers Connect error classification. | Indirect. | No known gap. |
| S3 client (`coreweave/s3.go`) | Go: [`s3_test.go`](coreweave/s3_test.go) covers isolation from ambient AWS configuration, a single bounded retry layer, client cache isolation per principal and refresh behavior. [`client_internal_test.go`](coreweave/client_internal_test.go) covers the per-attempt timeout. | Every Object Storage live test. | S3 endpoint selection from HCL and environment is unverified. [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| Validators (`internal/validators`) | Go: [`deprecated_enum_test.go`](internal/validators/deprecated_enum_test.go). | None. | No known gap. |
| Test harness (`internal/testutil`, root `acceptance_*_test.go`) | Go: [`sweepers_test.go`](internal/testutil/sweepers_test.go) covers sweeper runtime, age guard, dry run and concurrency. [`acceptance_conventions_test.go`](acceptance_conventions_test.go) and [`acceptance_prefixes_test.go`](acceptance_prefixes_test.go) cover naming and prefix conventions. | Sweeps run before each live suite. | Not user-visible. Keep the sweep safeguards when retiring live cases. |

## Resources

### CoreWeave Kubernetes Service (`coreweave/cks`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_cks_cluster` | TF: [`kube_api_access_integration_test.go`](coreweave/cks/kube_api_access_integration_test.go) covers lifecycle, drift, CIDR validation, unknown values, the feature gate, server validation errors, observations and an upgrade that omits access fields. `TestKubeAPIAccessTerraformFeatureGate` asserts that an upgrade sends exactly the `["version"]` update mask without access fields. [`private_access_integration_test.go`](coreweave/cks/private_access_integration_test.go) covers lifecycle, readback, validation and refresh. Go: [`kube_api_access_test.go`](coreweave/cks/kube_api_access_test.go), [`private_access_test.go`](coreweave/cks/private_access_test.go), [`update_mask_test.go`](coreweave/cks/update_mask_test.go), [`resource_names_test.go`](coreweave/cks/resource_names_test.go), and `TestClusterSchema` and `TestClusterServiceAccountOIDCIssuerURLPlan` in [`resource_cluster_test.go`](coreweave/cks/resource_cluster_test.go). | 9 required cases in [`resource_cluster_test.go`](coreweave/cks/resource_cluster_test.go). The non-blocking `cluster_lifecycle` case in [`nonblocking_acceptance_test.go`](coreweave/cks/nonblocking_acceptance_test.go) runs `testClusterResource`. | Whether an upgrade request leaves network, OIDC and webhook fields unset and then plans cleanly, node-port expansion versus shrink replacement, and terminal provisioning failure are unverified on PRs. [CLDAPI-1070](https://coreweave.atlassian.net/browse/CLDAPI-1070). Live reduction: [CLDAPI-1081](https://coreweave.atlassian.net/browse/CLDAPI-1081). |

### Networking (`coreweave/networking`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_networking_vpc` | TF: [`TestVpcEmptyIngressEgress`](coreweave/networking/resource_vpc_integration_test.go) checks planned and applied defaults for empty ingress and egress objects on create and update. [`prefix_type_integration_test.go`](coreweave/networking/prefix_type_integration_test.go) covers prefix-type lifecycle, import, deferred changes, unknown values and validation. Go: [`update_mask_test.go`](coreweave/networking/update_mask_test.go), [`prefix_type_test.go`](coreweave/networking/prefix_type_test.go), and `TestVpcSchema` and `TestVpcResourceModelSetPreservesEmptyDhcp` in [`resource_vpc_test.go`](coreweave/networking/resource_vpc_test.go). | `TestVpcResource` (lifecycle, host-prefix migration and validation subtests), `TestHostPrefixReplace` and `TestHostPrefixDefault` in [`resource_vpc_test.go`](coreweave/networking/resource_vpc_test.go). | Update masks for DHCP DNS servers and public-services ingress, remote drift and missing VPC handling are unverified on PRs. [CLDAPI-1071](https://coreweave.atlassian.net/browse/CLDAPI-1071). Live reduction: [CLDAPI-1081](https://coreweave.atlassian.net/browse/CLDAPI-1081). |

### Object Storage (`coreweave/object_storage`)

Live bucket operations use `US-LAB-01A`. The live suite checks the plan for a zone change and applies a name replacement in the lab.
[`s3_convergence_test.go`](coreweave/object_storage/s3_convergence_test.go) covers the mutation and readback phases that every bucket subresource shares.
[`resource_bucket_convergence_boundary_unit_test.go`](coreweave/object_storage/resource_bucket_convergence_boundary_unit_test.go) covers state retention when a create or update readback times out, for policy, versioning, lifecycle and inventory.

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_object_storage_bucket` | TF: `TestObjectStoragePostCreateInvalidRegion` in [`resource_bucket_post_create_integration_test.go`](coreweave/object_storage/resource_bucket_post_create_integration_test.go) applies and destroys a bucket. [`TestBucketZoneReplacement`](coreweave/object_storage/resource_bucket_integration_test.go) applies a cross-zone replacement against the local S3 server and verifies cleanup. `TestObjectStorageBucketLifecycle` in the same file applies a tagged bucket, checks the requested name and zone and the tags in state, and refreshes to an empty plan. It then changes the tags, restores them after remote drift, imports the bucket by name with its zone and tags, and clears the tags with an empty map and by leaving the attribute out. After the bucket is deleted outside Terraform, refresh drops it from state and the next apply creates it again. Destroy deletes the managed bucket and sends no request for a second, unmanaged bucket. Go: [`resource_bucket_create_unit_test.go`](coreweave/object_storage/resource_bucket_create_unit_test.go) covers ambiguous creates, reconciliation, propagation retries and identity retention on readiness timeout. [`resource_bucket_unit_test.go`](coreweave/object_storage/resource_bucket_unit_test.go) covers read retries and tags. | `TestBucketResource` in [`resource_bucket_test.go`](coreweave/object_storage/resource_bucket_test.go). | Name replacement is unverified on PRs. |
| `coreweave_object_storage_access_key` | TF: `TestAccessKeyTerraformLifecycle` and `TestAccessKeyTerraformImportReplacementNeedsDuration` in [`resource_access_key_unit_test.go`](coreweave/object_storage/resource_access_key_unit_test.go). Protocol: the same file covers lifecycle, read states, import, validation, failure retry and deleted records. | `TestAccAccessKeyResource` in [`resource_access_key_test.go`](coreweave/object_storage/resource_access_key_test.go). | No local gap. Credit this coverage in [CLDAPI-1082](https://coreweave.atlassian.net/browse/CLDAPI-1082). |
| `coreweave_object_storage_organization_access_policy` | Go: `TestOrganizationAccessPolicySchema` and `TestOrganizationAccessPolicyTestNames` in [`resource_organization_access_policy_test.go`](coreweave/object_storage/resource_organization_access_policy_test.go). | `TestOrganizationAccessPolicyResource` in the same file. | No local request or lifecycle test. Policy edits, lookup by name, import, deletion and denied calls are unverified on PRs. [CLDAPI-1072](https://coreweave.atlassian.net/browse/CLDAPI-1072). |
| `coreweave_object_storage_bucket_lifecycle_configuration` | TF: `TestObjectStorageBucketLifecycleConfigurationLifecycle` in [`resource_bucket_lifecycle_configuration_integration_test.go`](coreweave/object_storage/resource_bucket_lifecycle_configuration_integration_test.go) applies two rules and checks that each write addresses the bucket and carries exactly the configured rules. It changes one rule and removes the other in one write, and plans no changes for a matching configuration. It corrects an expiration changed outside Terraform, and imports the configuration by bucket name. A deprecated rule-level prefix stays in state and is never sent. After the configuration is deleted outside Terraform, refresh drops it from state and the next apply creates it again. Destroy deletes the configuration while the bucket stays. Go: [`resource_bucket_lifecycle_configuration_unit_test.go`](coreweave/object_storage/resource_bucket_lifecycle_configuration_unit_test.go) covers legacy prefix rules. [`resource_bucket_lifecycle_inventory_convergence_unit_test.go`](coreweave/object_storage/resource_bucket_lifecycle_inventory_convergence_unit_test.go) covers convergence retries. | `TestBucketLifecycleConfiguration` and `TestBucketLifecycleConfiguration_MultiRule` in [`resource_bucket_lifecycle_configuration_test.go`](coreweave/object_storage/resource_bucket_lifecycle_configuration_test.go). | Importing a bucket that has no lifecycle configuration, a missing bucket on refresh, denied reads and writes, and destroying a configuration that is already gone are unverified on PRs. No tracking issue exists yet. |
| `coreweave_object_storage_bucket_inventory` | Go: [`resource_bucket_inventory_unit_test.go`](coreweave/object_storage/resource_bucket_inventory_unit_test.go) covers expand, flatten and validators. [`resource_bucket_lifecycle_inventory_convergence_unit_test.go`](coreweave/object_storage/resource_bucket_lifecycle_inventory_convergence_unit_test.go) covers convergence retries. No TF test. | `TestBucketInventoryBasic`, `TestBucketInventoryIncludedObjectVersions`, `TestBucketInventoryIncludedObjectVersionsInvalid` and `TestBucketInventoryDisappears` in [`resource_bucket_inventory_test.go`](coreweave/object_storage/resource_bucket_inventory_test.go). | Apply, sibling inventories, update identity, import ID parsing and missing or denied reads are unverified on PRs. [CLDAPI-1069](https://coreweave.atlassian.net/browse/CLDAPI-1069). |
| `coreweave_object_storage_bucket_versioning` | TF: `TestObjectStorageBucketVersioningLifecycle` in [`resource_bucket_versioning_integration_test.go`](coreweave/object_storage/resource_bucket_versioning_integration_test.go) enables and suspends versioning and checks each write, a matching configuration that plans no changes, a remote status change that is planned and corrected, import by bucket name, a denied read that reports an error and keeps state, and destroy, which sends `Suspended`, keeps the bucket and tolerates a missing bucket. `TestObjectStorageBucketVersioningUnversionedBucket` imports an unversioned bucket. `TestObjectStoragePostCreateInvalidRegion` enables versioning on a new bucket. Go: [`resource_bucket_subresource_convergence_unit_test.go`](coreweave/object_storage/resource_bucket_subresource_convergence_unit_test.go) covers convergence retries. | `TestBucketVersioningResource` in [`resource_bucket_versioning_test.go`](coreweave/object_storage/resource_bucket_versioning_test.go). | Known defect, tracked in [CLDAPI-1281](https://coreweave.atlassian.net/browse/CLDAPI-1281): the documentation allows `Disabled` only for an unversioned bucket, but such a bucket is stored with an empty status, so a `Disabled` configuration never matches it and always plans an update. Applying a `Disabled` configuration, a missing bucket on refresh and denied writes are unverified on PRs. No tracking issue exists yet for these unverified cases. |
| `coreweave_object_storage_bucket_policy` | TF: `TestObjectStoragePostCreateInvalidRegion` applies a policy to a new bucket. `TestObjectStorageBucketPolicyLifecycle` in [`resource_bucket_policy_integration_test.go`](coreweave/object_storage/resource_bucket_policy_integration_test.go) applies a policy and checks that the write addresses the bucket and carries the configured statements. It plans no changes after the remote policy is rewritten as equivalent JSON, and corrects an action changed outside Terraform. It imports the policy by bucket name, and destroys the policy while the bucket stays. A policy or bucket deleted outside Terraform drops the policy from state on refresh. A denied read and a malformed remote document report an error and keep the policy in state. Protocol: `TestBucketPolicyFailedReadKeepsState` in [`resource_bucket_policy_unit_test.go`](coreweave/object_storage/resource_bucket_policy_unit_test.go) checks that the provider returns the state unchanged with those two errors and with a 404 that carries an unexpected error code. Go: [`resource_bucket_subresource_convergence_unit_test.go`](coreweave/object_storage/resource_bucket_subresource_convergence_unit_test.go) covers convergence retries and nil responses. | `TestBucketPolicyResourceRaw` and `TestBucketPolicyResourceDocument` in [`resource_bucket_policy_test.go`](coreweave/object_storage/resource_bucket_policy_test.go). | Importing a bucket that has no policy, denied writes, and destroying a policy that is already gone are unverified on PRs. No tracking issue exists yet. |
| `coreweave_object_storage_bucket_settings` | Protocol: [`resource_bucket_settings_unit_test.go`](coreweave/object_storage/resource_bucket_settings_unit_test.go) covers archive entitlement, retention, capacity caps, convergence and preserving the cap on destroy, against [`fake_cwobject_test.go`](coreweave/object_storage/fake_cwobject_test.go). Go: `TestBucketSettingsSchema` in [`resource_bucket_settings_test.go`](coreweave/object_storage/resource_bucket_settings_test.go). | `TestBucketSettingsResource` in [`resource_bucket_settings_test.go`](coreweave/object_storage/resource_bucket_settings_test.go). | Import, remote audit drift and missing versus denied bucket reads are unverified on PRs. [CLDAPI-1073](https://coreweave.atlassian.net/browse/CLDAPI-1073). |

### Inference (`coreweave/inference`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_inference_deployment` | TF: `TestDeploymentPDLifecycle` in [`deployment_pd_test.go`](coreweave/inference/deployment_pd_test.go) covers a disaggregated deployment. `TestDeploymentHotLoadImportNoop` in [`deployment_hotload_test.go`](coreweave/inference/deployment_hotload_test.go) covers HotLoad import. Go: [`resource_inference_deployment_test.go`](coreweave/inference/resource_inference_deployment_test.go) covers request builders and state mapping. [`resource_inference_deployment_internal_test.go`](coreweave/inference/resource_inference_deployment_internal_test.go) covers engine validation and polling. | `TestInferenceDeployment/lifecycle` in [`resource_inference_deployment_test.go`](coreweave/inference/resource_inference_deployment_test.go). `TestInferenceReservedCapacity/lifecycle` in [`resource_inference_integration_test.go`](coreweave/inference/resource_inference_integration_test.go). | An ordinary deployment lifecycle, plan-time engine errors and polling failures are unverified through Terraform. [CLDAPI-1075](https://coreweave.atlassian.net/browse/CLDAPI-1075). |
| `coreweave_inference_hot_load` | Go with a local Connect service: [`resource_inference_hot_load_test.go`](coreweave/inference/resource_inference_hot_load_test.go) covers lifecycle, destroy, lost create responses, missing reads, import and validation. | `TestInferenceHotLoadAcceptance` in [`resource_inference_hot_load_acceptance_test.go`](coreweave/inference/resource_inference_hot_load_acceptance_test.go) is opt-in. It needs `INFR_HOTLOAD_ACCEPTANCE=1` and staging fixtures, and CI doesn't run it. | No local gap. Keep it opt-in under [CLDAPI-1083](https://coreweave.atlassian.net/browse/CLDAPI-1083). |
| `coreweave_inference_capacity_claim` | Go: [`resource_inference_capacity_claim_test.go`](coreweave/inference/resource_inference_capacity_claim_test.go) covers schema, state mapping and request builders. | `TestInferenceCapacityClaim/lifecycle` in [`resource_inference_capacity_claim_test.go`](coreweave/inference/resource_inference_capacity_claim_test.go). `TestInferenceReservedCapacity/lifecycle`. | Resizing, replacement, allocation polling, import and missing claims are unverified on PRs. [CLDAPI-1076](https://coreweave.atlassian.net/browse/CLDAPI-1076). |
| `coreweave_inference_gateway` | TF: plan-only validation of endpoint configuration and W&B auth in [`resource_inference_gateway_test.go`](coreweave/inference/resource_inference_gateway_test.go). Go: the same file covers routing, auth and endpoint request and state mapping. | `TestInferenceGateway/lifecycle` in [`resource_inference_gateway_test.go`](coreweave/inference/resource_inference_gateway_test.go). `TestInferenceReservedCapacity/lifecycle`. | Updates, import, routing drift and missing or denied reads are unverified on PRs. [CLDAPI-1078](https://coreweave.atlassian.net/browse/CLDAPI-1078). |

### IAM (`coreweave/iam`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_workload_federation_oidc_config` | TF: [`resource_oidc_config_integration_test.go`](coreweave/iam/resource_oidc_config_integration_test.go) covers lifecycle, not-found removal, empty responses, update retention and issuer validation. Go: [`resource_oidc_config_test.go`](coreweave/iam/resource_oidc_config_test.go). | None. | Map the import and failure-state retention criteria. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). Federation needs a QA prerequisite. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_iam_service_account_oidc_trust_config` | TF: [`resource_oidc_trust_config_integration_test.go`](coreweave/iam/resource_oidc_trust_config_integration_test.go) covers lifecycle, CEL normalization, empty responses, identity retention and input validation. Go: [`resource_oidc_trust_config_test.go`](coreweave/iam/resource_oidc_trust_config_test.go). | None. | Same as `coreweave_workload_federation_oidc_config`. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). |
| `coreweave_iam_service_account` | TF: [`resource_service_account_integration_test.go`](coreweave/iam/resource_service_account_integration_test.go) covers lifecycle, activation drift, eventual readback, empty responses and input validation. Go: [`resource_test.go`](coreweave/iam/resource_test.go). | `TestAccIAMServiceAccountResource` in [`resource_service_account_acceptance_test.go`](coreweave/iam/resource_service_account_acceptance_test.go). | Map tests to activation drift, readback and import. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_iam_access_policy` | TF: [`resource_access_policy_integration_test.go`](coreweave/iam/resource_access_policy_integration_test.go) covers lifecycle, duplicate sets, not-found handling, readback retry, activation drift and import hints. Go: [`resource_access_policy_test.go`](coreweave/iam/resource_access_policy_test.go). | `TestAccIAMAccessPolicyResource` in [`resource_access_policy_acceptance_test.go`](coreweave/iam/resource_access_policy_acceptance_test.go). | Same as `coreweave_iam_service_account`. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080), [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |

### Container Registry (`coreweave/container_registry`)

Protocol tests in [`resource_common_test.go`](coreweave/container_registry/resource_common_test.go) and [`review_regression_test.go`](coreweave/container_registry/review_regression_test.go) run against a local registry fake.
Several of them loop over both child resources, `access_configuration` and `lifecycle_policy`.

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_container_registry_namespace` | TF: `TestNamespaceTerraformRecovery` and `TestNamespaceTerraformChildIdentityPlanning` in [`resource_terraform_test.go`](coreweave/container_registry/resource_terraform_test.go). Protocol: the shared files cover quotas, bootstrap, conflicts, non-empty deletes, import, parent disappearance and recovery. [`resource_validation_test.go`](coreweave/container_registry/resource_validation_test.go) covers configuration validation. Go: [`content_test.go`](coreweave/container_registry/content_test.go), [`diagnostics_test.go`](coreweave/container_registry/diagnostics_test.go) and [`resource_timeouts_test.go`](coreweave/container_registry/resource_timeouts_test.go). | `TestAccNamespaceQuota` in [`resource_namespace_test.go`](coreweave/container_registry/resource_namespace_test.go). `TestAccNamespaceBootstrap` and `TestAccNamespaceNonemptyDestroy` in [`resource_namespace_safety_test.go`](coreweave/container_registry/resource_namespace_safety_test.go). | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_access_configuration` | TF: `TestNamespaceTerraformChildIdentityPlanning` in [`resource_terraform_test.go`](coreweave/container_registry/resource_terraform_test.go) applies it with its namespace and checks that a namespace update plans no change and sends no write for it. Protocol: `TestSingletonNoopAndReset`, `TestSingletonReplacementAndDestroy` and `TestImportAndParentDisappearance` in the shared files cover both children. `TestCompetingAccessRevision`, `TestUncertainAccessCommitDoesNotAllocateAgain`, `TestFailedAccessUpdateKeepsResponse`, `TestSupersededAccessRecoveryClearsOnRefresh` and `TestUncertainAccessCreateKeepsOwnershipWithoutRefresh` cover access-specific recovery. Go: `TestAccessRoundTripAndValidation` in [`content_test.go`](coreweave/container_registry/content_test.go). | `TestAccAccessConfiguration` and `TestAccAccessConfigurationIPACL` in [`resource_access_configuration_test.go`](coreweave/container_registry/resource_access_configuration_test.go). | Updating and importing it through Terraform are unverified on PRs. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_lifecycle_policy` | TF: `TestNamespaceTerraformChildIdentityPlanning` applies it with its namespace and checks that a namespace update plans no change and sends no write for it. Protocol: the shared singleton, import and parent-disappearance tests cover both children. `TestUnacknowledgedLifecycleHandoffIsBounded` covers lifecycle handoff. | `TestAccLifecyclePolicy` in [`resource_lifecycle_policy_test.go`](coreweave/container_registry/resource_lifecycle_policy_test.go). | Updating and importing it through Terraform are unverified on PRs. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |

### Sandbox (`coreweave/sandbox`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_sandbox_managed_runner` | TF: [`resource_managed_runner_integration_test.go`](coreweave/sandbox/resource_managed_runner_integration_test.go). `TestManagedRunnerLegacyNetworkPolicyMigration` covers migration without a remote rewrite. `TestManagedRunnerImportAndReplacement` covers zone replacement. `TestManagedRunnerDriftAndRemoteDeletion` covers drift and recreation. `TestManagedRunnerStaleEtag` covers stale etags without a retry. `TestManagedRunnerMissingDuringUpdate` covers a missing runner. Go: [`runner_model_test.go`](coreweave/sandbox/runner_model_test.go) and [`network_aliases_test.go`](coreweave/sandbox/network_aliases_test.go). | None. Sandbox has no live suite. | No local lifecycle gap. Deployed runner behavior is untested before release. Owner: Cloud Platform API team (`@coreweave/cloud-platform-api-team`, the repository's code owner). No tracking issue exists yet. |

### Telemetry Relay (`coreweave/observability`)

[Local Connect service and regression tests](coreweave/observability/relay_integration_test.go) exercise the generated client with Terraform. [Release cases](coreweave/observability/relay_acceptance_test.go) are non-blocking until verified in QA.

| Resource | PR coverage | Live | Remaining risk |
| --- | --- | --- | --- |
| `coreweave_observability_telemetry_relay_endpoint_https` | TF `TestForwardingEndpointHTTPSIntegration`, `TestRelayCreateGuard` and `TestRelayCredentialRepair` cover validation, import, drift, disappearance, rename, TLS, compression and credential actions. | `relay_credentials` and `relay_pipeline` | No delivery check. An out-of-band secret replacement is opaque. |
| `coreweave_observability_telemetry_relay_endpoint_s3` | TF `TestForwardingEndpointS3Integration` covers lifecycle, import, disappearance, session tokens and denied rotation. | `relay_s3` | Successful rotation needs keys authorized for the bucket. |
| `coreweave_observability_telemetry_relay_pipeline` | TF `TestForwardingPipelineIntegration`, `TestRelayRejectDisable` and `TestRelayPipelineUpdate` cover validation, import, replacement, disappearance, repoint and stale status. Go `TestPipelineReconciliation` covers deadlines and concurrent changes. | `relay_pipeline` | One lab stream and HTTPS sink exercise provisioning. Connector delivery across all stream and sink combinations is outside provider coverage. |

## Data sources

| Data source | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_caller_identity` | Protocol with local raw HTTP: `TestCallerIdentityDataSourceRead` and `TestCallerIdentityDataSourceReadErrors` in [`data_source_caller_identity_test.go`](coreweave/caller_identity/data_source_caller_identity_test.go). | `TestAccCallerIdentityDataSource` in the same file. | Confirm the recorded criteria and close. [CLDAPI-1079](https://coreweave.atlassian.net/browse/CLDAPI-1079). |
| `coreweave_cks_cluster` | TF: read in [`kube_api_access_integration_test.go`](coreweave/cks/kube_api_access_integration_test.go) and [`private_access_integration_test.go`](coreweave/cks/private_access_integration_test.go). | Read in [`resource_cluster_test.go`](coreweave/cks/resource_cluster_test.go) cases. | Covered with the resource. [CLDAPI-1070](https://coreweave.atlassian.net/browse/CLDAPI-1070). |
| `coreweave_networking_vpc` | TF: every test in [`prefix_type_integration_test.go`](coreweave/networking/prefix_type_integration_test.go) declares it through the shared `prefixTypeConfig` configuration. `TestVpcPrefixTypeTerraformLifecycle` asserts the prefix count in data-source state. | Read in `TestVpcResource`. | Reading a remote change and denied lookups are unverified. [CLDAPI-1071](https://coreweave.atlassian.net/browse/CLDAPI-1071). |
| `coreweave_object_storage_bucket_policy_document` | Go: [`data_source_bucket_policy_document_unit_test.go`](coreweave/object_storage/data_source_bucket_policy_document_unit_test.go). It calls no API. TF: `TestObjectStorageBucketPolicyLifecycle` applies a two-statement document with a principal and a condition as bucket policy input. | Used by `TestBucketPolicyResourceDocument`. | No local gap. |
| `coreweave_inference_deployment_parameters` | Go: [`data_source_inference_deployment_parameters_internal_test.go`](coreweave/inference/data_source_inference_deployment_parameters_internal_test.go). | `TestInferenceDeploymentParameters/read` in [`resource_inference_deployment_test.go`](coreweave/inference/resource_inference_deployment_test.go). | Nested options in state and failed lookups are unverified through Terraform. [CLDAPI-1075](https://coreweave.atlassian.net/browse/CLDAPI-1075). |
| `coreweave_inference_capacity_claim_parameters` | None. | `TestInferenceCapacityClaimParameters/read` in [`resource_inference_capacity_claim_test.go`](coreweave/inference/resource_inference_capacity_claim_test.go). | Zone and instance-type association and failed RPCs are unverified on PRs. [CLDAPI-1076](https://coreweave.atlassian.net/browse/CLDAPI-1076). |
| `coreweave_inference_gateway_parameters` | None. | `TestInferenceGatewayParameters/read` in [`resource_inference_gateway_test.go`](coreweave/inference/resource_inference_gateway_test.go). | Zone sets and failed lookups are unverified on PRs. [CLDAPI-1078](https://coreweave.atlassian.net/browse/CLDAPI-1078). |
| `coreweave_workload_federation_oidc_config` | TF: `TestOIDCConfigDataSourceLookup` and `TestOIDCConfigDataSourceDiagnostics` in [`data_source_oidc_config_test.go`](coreweave/iam/data_source_oidc_config_test.go). | None. | Confirm ID and issuer/audience lookups and invalid or missing matches. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). |
| `coreweave_iam_access_policy_roles` | TF: `TestAccessPolicyRolesDataSource` in [`data_source_access_policy_roles_test.go`](coreweave/iam/data_source_access_policy_roles_test.go). | None. | Added in #578 after the epic was written. No known gap. |
| `coreweave_container_registry_namespace` | Protocol: `TestDiscoveryProtocol` in [`resource_common_test.go`](coreweave/container_registry/resource_common_test.go). | `TestAccNamespaceDataSource` in [`data_source_namespace_test.go`](coreweave/container_registry/data_source_namespace_test.go). | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_namespaces` | Protocol: `TestDiscoveryProtocol`. Go: `TestPagination` in [`content_test.go`](coreweave/container_registry/content_test.go) calls `listNamespaces` directly. | `TestAccNamespacesDataSource` in [`data_source_namespaces_test.go`](coreweave/container_registry/data_source_namespaces_test.go). | A later-page namespace in data-source state is unverified. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_zones` | Protocol: `TestDiscoveryProtocol`. | `TestAccZonesDataSource` in [`data_source_zones_test.go`](coreweave/container_registry/data_source_zones_test.go). | Zone values, sort order and failed reads aren't asserted. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_observability_telemetry_relay_stream` | TF `TestTelemetryStreamIntegration` reads logs and metrics from local fixtures. | `relay_pipeline` | Stream availability depends on cluster registration. |

## Live acceptance baseline

Ordinary PRs run zero QA jobs.
Release PRs select all eight suites for parallel execution in the [release acceptance matrix](.github/workflows/release-acceptance.yml).

### Cases, steps and resource operations

Live cases count top-level tests and each parameterized subtest that skips without `TF_ACC`.
A subtest that runs its steps for several parameters counts once per parameter, so `TestAccNamespaceBootstrap` counts twice.
Steps count every Terraform test step, parsed from the test source with `go/ast`, so comments and strings can't split a step.
Steps stored in variables and plan checks built by local helpers were classified by reading the test, as in `TestClusterResource_V6FieldsCreateOnly` and `TestInferenceHotLoadAcceptance`.
Mutating steps exclude import, plan-only and expected-error steps, steps whose plan checks expect only no-op actions or an empty plan, and data-source-only cases.

Mutating steps estimate how many test steps change resources.
They aren't a count of resource operations.
One step can create several resources: `TestInferenceReservedCapacity` creates a capacity claim, a gateway and a deployment in one step.

Estimated operations count the resource operations each case performs, read from its steps and configurations:

* A create, an in-place update and a destroy count 1 per resource.
* A replacement counts 2 per resource, because it destroys and recreates the resource.
* Removing a resource from the configuration counts 1 destroy.
* Teardown counts 1 destroy per resource still in state at the end.
* Data sources, imports, plan-only steps, expected errors and no-op steps count 0.

For example, IAM's five mutating steps perform eight operations.
The access policy is created, updated and destroyed, for three.
The service account is created, updated, replaced by a taint and destroyed, for five.

| Suite | Live cases | Steps | Mutating steps | Estimated operations |
| --- | --- | --- | --- | --- |
| `caller_identity` | 1 | 1 | 0 | 0 |
| `cks` (required) | 9 | 36 | 26 | 56 |
| `cks` (non-blocking `cluster_lifecycle`) | 1 | 7 | 3 | 7 |
| `networking` | 7 | 20 | 10 | 17 |
| `object_storage` | 13 | 62 | 41 | 84 |
| `inference` | 7 | 16 | 7 | 17 |
| `container_registry` | 10 | 30 | 24 | 37 |
| `iam` | 2 | 9 | 5 | 8 |
| `observability` (non-blocking) | 3 | 5 | 4 | 9 |
| **Required total** | **49** | **174** | **113** | **219** |

`caller_identity` and the three Inference `*_parameters` cases only read data sources, so they change no resources.
`networking` runs seven live subtests from three test functions.

Telemetry Relay uses one connector lifecycle, one HTTPS rotation and one S3 creation. Release runtime has not been measured.

The estimates leave out work outside Terraform resources:

* `TestBucketInventoryDisappears` deletes its inventory configuration through S3 before teardown, so its teardown destroys two resources instead of three.
* `TestAccNamespaceNonemptyDestroy` pushes one image to its namespace and makes one delete attempt that is expected to fail.
  Its `force_destroy` update changes only Terraform state.
* Container Registry access configurations and lifecycle policies are singletons, so their create and destroy are an update and a reset of the namespace's settings.
* One networking subtest expects the API to reject a create.

### Release-PR job runtime

Each suite runs a sweep job, then its required test job and its non-blocking runner in parallel.
Times are job durations from the 0.29.0 release PR (#549) and the 0.28.0 release PR (#547).

| Suite | Sweep | Required tests | Non-blocking runner |
| --- | --- | --- | --- |
| `caller_identity` | 28s / 32s | 35s / 36s | 45s / 36s |
| `cks` | 28s / 33s | 26m 24s / 28m 15s | 13m 39s / 12m 23s |
| `networking` | 26s / 30s | 41s / 49s | 46s / 44s |
| `object_storage` | 28s / 33s | 3m 27s / 3m 33s | 38s / 46s |
| `inference` | 29s / 35s | 5m 15s / 11m 47s | 45s / 43s |
| `container_registry` | 32s / 35s | 3m 32s / 3m 41s | 43s / 50s |
| `iam` | Not yet measured | Not yet measured | Not yet measured |

Only `cks` has a non-blocking case.
The other non-blocking runners find no cases and report job overhead only.
Suites run in parallel, so the slowest job sets the release-PR acceptance time.
In #547, CKS finished last, 28m 50s after the first sweep started.
In #549, CKS finished 26m 54s after the first sweep started, but the Object Storage test job waited 27 minutes after its sweep and finished last at 31m 25s.

IAM live tests were added after the 0.29.0 release, and no release PR has completed them yet.
The 0.30.0 release PR (#557) attempted them in [run 48819645408](https://github.com/coreweave/terraform-provider-coreweave/actions/runs/48819645408) on December 11, 2026.
Its IAM sweep failed after 3m 26s because requests to the QA caller identity endpoint timed out, so the IAM test and non-blocking jobs were skipped.
The PR merged while the acceptance run for its final commit was waiting for `QA` environment approval, so that run measured nothing either.
Record IAM runtime from the first release PR whose IAM jobs complete.

### Opt-in cases

These cases are excluded from the CI baseline above:

| Case | Steps | Mutating steps | Estimated operations | Prerequisites |
| --- | --- | --- | --- | --- |
| `TestInferenceHotLoadAcceptance` | 12 | 4 | 8 | `TF_ACC=1`, `INFR_HOTLOAD_ACCEPTANCE=1`, staging and checkpoint fixtures, and a GPU. |
