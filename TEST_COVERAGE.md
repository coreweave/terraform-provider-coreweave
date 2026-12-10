# Test coverage inventory

This inventory maps every registered resource, data source and shared client to the tests that protect it.
It records which tests run on every pull request (PR), which need live QA, and what user-visible risk remains.
It supports [CLDAPI-1064](https://coreweave.atlassian.net/browse/CLDAPI-1064), which moves provider behavior into ordinary PR tests and keeps live acceptance for release PRs.

Update the affected rows in the same PR that adds, moves or retires a test.
When a story closes a gap, replace the story link with the tests that now cover it.

## Test types

| Type | Meaning | Runs on |
| --- | --- | --- |
| **TF** | Terraform plans and applies configuration through `terraform-plugin-testing` against a local fake service with dummy credentials. | Every PR |
| **Protocol** | The test calls the provider's protocol-v6 server directly, without the Terraform CLI. | Every PR |
| **Go** | The test calls Go functions directly, such as request builders, state mappers, validators and retry logic. | Every PR |
| **Live** | Terraform runs against deployed QA services and creates real resources. These tests skip unless `TF_ACC` is set. | Release PRs only |

TF tests against a local fake should use `provider.LocalTestProtoV6ProviderFactories(interval)`.
Its provider polls at `interval` instead of the production polling intervals, retry backoff and readback confirmation delays, so pending states resolve in milliseconds.
Timeouts are unchanged.
Object Storage and Inference resources read this setting.
Live tests keep using `provider.TestProtoV6ProviderFactories`.

## Running the PR tests

Run the PR tests with `TF_ACC` unset:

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
| Provider configuration (`internal/provider`) | Go: `TestBuildClientRejectsUnusableEndpointFromEnv`, `TestBuildClientRequiresTokenSource`, `TestBuildClientUsesDefaultEndpoint`, `TestResolveHTTPTimeouts`, `TestParseDurationRejectsNonPositiveValues`. | Every live test configures the provider. | No test runs Terraform configuration through `Configure`. HCL versus environment precedence, the user-agent, timeout plumbing to each client and `Configure` diagnostics are unverified. [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| API client, raw HTTP and Connect (`coreweave/client.go`, `retry.go`, `loginterceptor.go`) | Go: `client_test.go` (11 tests) covers authentication, token refresh on raw HTTP and Connect retries, large Connect responses and API error handling. `retry_test.go` covers transport and response retry classification. `TestTFLogInterceptor` covers request logging. | Indirect. | No known gap. End-to-end endpoint and user-agent selection belongs to [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| Authentication (`internal/auth`) | Go: `token_source_test.go` (10 tests) covers static tokens, per-attempt tokens, origin scoping, unusable endpoints and error propagation. `TestClassifyError` covers Connect error classification. | Indirect. | No known gap. |
| S3 client (`coreweave/s3.go`) | Go: `s3_test.go` (10 tests) covers isolation from ambient AWS configuration, a single bounded retry layer, client cache isolation per principal and refresh behavior. `TestNewClientWithOptionsAppliesS3AttemptTimeout` covers the per-attempt timeout. | Every Object Storage live test. | S3 endpoint selection from HCL and environment is unverified. [CLDAPI-1067](https://coreweave.atlassian.net/browse/CLDAPI-1067). |
| Validators (`internal/validators`) | Go: `deprecated_enum_test.go` (4 tests). | None. | No known gap. |
| Test harness (`internal/testutil`, root `acceptance_*_test.go`) | Go: sweeper runtime, age guard, dry run and concurrency. Acceptance naming and prefix conventions. | Sweeps run before each live suite. | Not user-visible. Keep the sweep safeguards when retiring live cases. |

## Resources

### CoreWeave Kubernetes Service (`coreweave/cks`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_cks_cluster` | TF: `kube_api_access_integration_test.go` (15 tests) covers lifecycle, drift, CIDR validation, unknown values, the feature gate, server validation errors, observations and an upgrade that omits access fields. `private_access_integration_test.go` (4 tests) covers lifecycle, readback, validation and refresh. Go: `kube_api_access_test.go` (13 tests), `private_access_test.go`, `TestClusterSchema`, `TestClusterServiceAccountOIDCIssuerURLPlan`, `TestBuildUpdateRequest`, `resource_names_test.go`. | 9 required cases in `resource_cluster_test.go`. The non-blocking `cluster_lifecycle` case runs `testClusterResource`. | The upgrade request mask, node-port expansion versus shrink replacement and terminal provisioning failure are verified only live. [CLDAPI-1070](https://coreweave.atlassian.net/browse/CLDAPI-1070). Live reduction: [CLDAPI-1081](https://coreweave.atlassian.net/browse/CLDAPI-1081). |

### Networking (`coreweave/networking`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_networking_vpc` | TF: `prefix_type_integration_test.go` (6 tests) covers prefix-type lifecycle, import, deferred changes, unknown values and validation. Go: `TestBuildUpdateMask`, `prefix_type_test.go` (6 tests), `TestVpcSchema`, `TestVpcResourceModelSetPreservesEmptyDhcp`. | `TestVpcResource` (lifecycle, host-prefix migration and validation subtests), `TestHostPrefixReplace`, `TestHostPrefixDefault`. | Update masks for DHCP DNS servers and public-services ingress, remote drift and missing VPC handling are verified only live or not at all. [CLDAPI-1071](https://coreweave.atlassian.net/browse/CLDAPI-1071). Live reduction: [CLDAPI-1081](https://coreweave.atlassian.net/browse/CLDAPI-1081). |

### Object Storage (`coreweave/object_storage`)

All Object Storage live tests use zone `US-EAST-04A`.
TF tests for bucket resources use the shared `newFakeObjectStorage` fixture in `fake_object_storage_test.go`.
It serves dummy S3 credentials and a stateful subset of the S3 API, records every S3 request, and can script S3 errors with `failNext`.
Add an S3 operation to the fixture when a test needs it.
`TestObjectStoragePostCreateInvalidRegion` is currently the only TF test that uses it.

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_object_storage_bucket` | TF: `TestObjectStoragePostCreateInvalidRegion` applies and destroys a bucket with its subresources. Go: `resource_bucket_create_unit_test.go` (10 tests) covers ambiguous creates, reconciliation, propagation retries and identity retention on readiness timeout. `resource_bucket_unit_test.go` (7 tests) covers read retries and tags. | `TestBucketResource` (8 steps). | Tag updates, clearing, remote tag drift, import and remote deletion are verified only live. [CLDAPI-1066](https://coreweave.atlassian.net/browse/CLDAPI-1066). |
| `coreweave_object_storage_access_key` | TF: `TestAccessKeyTerraformLifecycle`, `TestAccessKeyTerraformImportReplacementNeedsDuration`. Go: lifecycle, read states, import, validation, failure retry and deleted records. | `TestAccAccessKeyResource`. | No local gap. Credit this coverage in [CLDAPI-1082](https://coreweave.atlassian.net/browse/CLDAPI-1082). |
| `coreweave_object_storage_organization_access_policy` | Go: `TestOrganizationAccessPolicySchema`, `TestOrganizationAccessPolicyTestNames`. | `TestOrganizationAccessPolicyResource`. | No local request or lifecycle test. Policy edits, lookup by name, import, deletion and denied calls are unverified on PRs. [CLDAPI-1072](https://coreweave.atlassian.net/browse/CLDAPI-1072). |
| `coreweave_object_storage_bucket_lifecycle_configuration` | TF: `TestObjectStoragePostCreateInvalidRegion`. Go: `TestFlattenLifecycleRulesPreservesDeprecatedPrefixForMissingIDs`, convergence and readback-timeout tests. | `TestBucketLifecycleConfiguration`, `TestBucketLifecycleConfiguration_MultiRule`. | Rule edits and removal, import, remote changes and destroy are verified only live. [CLDAPI-1068](https://coreweave.atlassian.net/browse/CLDAPI-1068). |
| `coreweave_object_storage_bucket_inventory` | TF: `TestObjectStoragePostCreateInvalidRegion`. Go: `resource_bucket_inventory_unit_test.go` (9 tests) covers expand, flatten and validators, plus convergence and readback-timeout tests. | `TestBucketInventoryBasic`, `TestBucketInventoryIncludedObjectVersions`, `TestBucketInventoryIncludedObjectVersionsInvalid`, `TestBucketInventoryDisappears`. | Sibling inventories, update identity, import ID parsing and missing or denied reads are unverified on PRs. [CLDAPI-1069](https://coreweave.atlassian.net/browse/CLDAPI-1069). |
| `coreweave_object_storage_bucket_versioning` | TF: `TestObjectStoragePostCreateInvalidRegion`. Go: convergence and readback-timeout tests. | `TestBucketVersioningResource`. | Enable and suspend transitions, import, unversioned buckets and destroy behavior are verified only live. [CLDAPI-1077](https://coreweave.atlassian.net/browse/CLDAPI-1077). |
| `coreweave_object_storage_bucket_policy` | TF: `TestObjectStoragePostCreateInvalidRegion`. Go: convergence, nil-response and readback-timeout tests. | `TestBucketPolicyResourceRaw`, `TestBucketPolicyResourceDocument`. | Equivalent JSON, remote drift, import and missing or denied reads are verified only live or not at all. [CLDAPI-1074](https://coreweave.atlassian.net/browse/CLDAPI-1074). |
| `coreweave_object_storage_bucket_settings` | Protocol: `resource_bucket_settings_unit_test.go` (16 tests) covers archive entitlement, retention, capacity caps, convergence and preserving the cap on destroy. Go: `TestBucketSettingsSchema`. | `TestBucketSettingsResource`. | Import, remote audit drift and missing versus denied bucket reads are unverified on PRs. [CLDAPI-1073](https://coreweave.atlassian.net/browse/CLDAPI-1073). |

### Inference (`coreweave/inference`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_inference_deployment` | TF: `TestDeploymentPDLifecycle` (disaggregated deployment), `TestDeploymentHotLoadImportNoop`. Go: request builders, state mapping, validation and polling (`TestValidateEngineAvailable`, `TestResourcesAppliedRefresh`, `TestUpdateStateChangeConf`, `TestDeleteStateChangeConf`, `TestDeletedRefresh`). | `TestInferenceDeployment/lifecycle`, `TestInferenceReservedCapacity/lifecycle`. | An ordinary deployment lifecycle, plan-time engine errors and polling failures are unverified through Terraform. [CLDAPI-1075](https://coreweave.atlassian.net/browse/CLDAPI-1075). |
| `coreweave_inference_hot_load` | Go with a local Connect service: `resource_inference_hot_load_test.go` (7 tests) covers lifecycle, destroy, lost create responses, missing reads, import and validation. | `TestInferenceHotLoadAcceptance` is opt-in. It needs `INFR_HOTLOAD_ACCEPTANCE=1` and staging fixtures, and CI doesn't run it. | No local gap. Keep it opt-in under [CLDAPI-1083](https://coreweave.atlassian.net/browse/CLDAPI-1083). |
| `coreweave_inference_capacity_claim` | Go: schema, state mapping and request builders (7 tests). | `TestInferenceCapacityClaim/lifecycle`, `TestInferenceReservedCapacity/lifecycle`. | Resizing, replacement, allocation polling, import and missing claims are verified only live. [CLDAPI-1076](https://coreweave.atlassian.net/browse/CLDAPI-1076). |
| `coreweave_inference_gateway` | TF: plan-only validation of endpoint configuration and W&B auth. Go: routing, auth and endpoint request and state mapping (12 tests). | `TestInferenceGateway/lifecycle`, `TestInferenceReservedCapacity/lifecycle`. | Updates, import, routing drift and missing or denied reads are verified only live. [CLDAPI-1078](https://coreweave.atlassian.net/browse/CLDAPI-1078). |

### IAM (`coreweave/iam`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_iam_oidc_config` | TF: `resource_oidc_config_integration_test.go` (11 tests) covers lifecycle, not-found removal, empty responses, update retention and issuer validation. Go: `resource_oidc_config_test.go` (10 tests). | None. | Map the import and failure-state retention criteria. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). Federation needs a QA prerequisite. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_iam_oidc_trust_config` | TF: `resource_oidc_trust_config_integration_test.go` (16 tests) covers lifecycle, CEL normalization, empty responses, identity retention and input validation. Go: `resource_oidc_trust_config_test.go` (10 tests). | None. | Same as `coreweave_iam_oidc_config`. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). |
| `coreweave_iam_service_account` | TF: `resource_service_account_integration_test.go` (15 tests) covers lifecycle, activation drift, eventual readback, empty responses and input validation. Go: `resource_test.go` (9 tests). | `TestAccIAMServiceAccountResource`. | Map tests to activation drift, readback and import. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_iam_access_policy` | TF: `resource_access_policy_integration_test.go` (8 tests) covers lifecycle, duplicate sets, not-found handling, readback retry, activation drift and import hints. Go: `resource_access_policy_test.go` (10 tests). | `TestAccIAMAccessPolicyResource`. | Same as `coreweave_iam_service_account`. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080), [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |

### Container Registry (`coreweave/container_registry`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_container_registry_namespace` | TF: `TestNamespaceTerraformRecovery`, `TestNamespaceTerraformChildIdentityPlanning`. Protocol: `resource_common_test.go` (16 tests) and `review_regression_test.go` (19 tests) cover quotas, bootstrap, conflicts, non-empty deletes, import, parent disappearance and recovery. Go: content, diagnostics, validation and timeouts. | `TestAccNamespaceQuota`, `TestAccNamespaceBootstrap`, `TestAccNamespaceNonemptyDestroy`. | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_access_configuration` | TF: `TestNamespaceTerraformChildIdentityPlanning`. Protocol: competing revisions, uncertain commits and failed updates. | `TestAccAccessConfiguration`, `TestAccAccessConfigurationIPACL`. | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_lifecycle_policy` | TF: `TestNamespaceTerraformChildIdentityPlanning`. Protocol: singleton ownership, policy conflicts and failed updates. | `TestAccLifecyclePolicy`. | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |

### Sandbox (`coreweave/sandbox`)

| Resource | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_sandbox_managed_runner` | TF: `resource_managed_runner_integration_test.go` (14 tests). `TestManagedRunnerLegacyNetworkPolicyMigration` covers migration without a remote rewrite. `TestManagedRunnerImportAndReplacement` covers zone replacement. `TestManagedRunnerDriftAndRemoteDeletion` covers drift and recreation. `TestManagedRunnerStaleEtag` covers stale etags without a retry. `TestManagedRunnerMissingDuringUpdate` covers a missing runner. Go: `runner_model_test.go` (13 tests), `network_aliases_test.go`. | None. Sandbox has no live suite. | No local lifecycle gap. Deployed runner behavior is untested before release. |

## Data sources

| Data source | Covered on every PR | Live | Remaining risk and owner |
| --- | --- | --- | --- |
| `coreweave_caller_identity` | Protocol with local raw HTTP: `TestCallerIdentityDataSourceRead`, `TestCallerIdentityDataSourceReadErrors`. | `TestAccCallerIdentityDataSource`. | Confirm the recorded criteria and close. [CLDAPI-1079](https://coreweave.atlassian.net/browse/CLDAPI-1079). |
| `coreweave_cks_cluster` | TF: read in `kube_api_access_integration_test.go` and `private_access_integration_test.go`. | Read in `resource_cluster_test.go` cases. | Covered with the resource. [CLDAPI-1070](https://coreweave.atlassian.net/browse/CLDAPI-1070). |
| `coreweave_networking_vpc` | TF: `TestVpcPrefixTypeFilteredDependency`. | Read in `TestVpcResource`. | Reading a remote change and denied lookups are unverified. [CLDAPI-1071](https://coreweave.atlassian.net/browse/CLDAPI-1071). |
| `coreweave_object_storage_bucket_policy_document` | Go: `TestBuildPolicyDocumentPreservesCondition`, `TestBuildPolicyDocumentReturnsConditionDiagnostics`. It calls no API. | Used by `TestBucketPolicyResourceDocument`. | Representative output isn't checked as bucket policy input. [CLDAPI-1074](https://coreweave.atlassian.net/browse/CLDAPI-1074). |
| `coreweave_inference_deployment_parameters` | Go: `TestRuntimeEngineOptionsValue`, `TestRuntimeEngineOptionsValue_Empty`. | `TestInferenceDeploymentParameters/read`. | Nested options in state and failed lookups are unverified through Terraform. [CLDAPI-1075](https://coreweave.atlassian.net/browse/CLDAPI-1075). |
| `coreweave_inference_capacity_claim_parameters` | None. | `TestInferenceCapacityClaimParameters/read`. | Zone and instance-type association and failed RPCs are unverified on PRs. [CLDAPI-1076](https://coreweave.atlassian.net/browse/CLDAPI-1076). |
| `coreweave_inference_gateway_parameters` | None. | `TestInferenceGatewayParameters/read`. | Zone sets and failed lookups are unverified on PRs. [CLDAPI-1078](https://coreweave.atlassian.net/browse/CLDAPI-1078). |
| `coreweave_iam_oidc_config` | TF: `TestOIDCConfigDataSourceLookup`, `TestOIDCConfigDataSourceDiagnostics`. | None. | Confirm ID and issuer/audience lookups and invalid or missing matches. [CLDAPI-1080](https://coreweave.atlassian.net/browse/CLDAPI-1080). |
| `coreweave_iam_access_policy_roles` | TF: `TestAccessPolicyRolesDataSource`. | None. | Added in #578 after the epic was written. No known gap. |
| `coreweave_container_registry_namespace` | Protocol: `resource_common_test.go` reads. | `TestAccNamespaceDataSource`. | No local gap. Live purpose: [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_namespaces` | Protocol: `TestPagination`, `resource_common_test.go` reads. | `TestAccNamespacesDataSource`. | A later-page namespace in data-source state is unverified. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |
| `coreweave_container_registry_zones` | Protocol: `TestDiscoveryProtocol`. | `TestAccZonesDataSource`. | Zone values, sort order and failed reads aren't asserted. [CLDAPI-1084](https://coreweave.atlassian.net/browse/CLDAPI-1084). |

## Live acceptance baseline

Ordinary PRs run zero QA jobs.
Release PRs run every suite in the order `caller_identity`, `cks`, `networking`, `object_storage`, `inference`, `container_registry` and `iam`.

Live cases count top-level tests and parameterized subtests that skip without `TF_ACC`.
Apply steps count Terraform steps that are neither import nor plan-only, read from the test source.
Each apply step creates, updates or replaces at least one resource, and each case also destroys its resources at the end.
Read the step counts as approximate resource operations.

| Suite | Live cases | Steps | Apply steps | Release-PR test job, #549 (0.29.0) | #547 (0.28.0) |
| --- | --- | --- | --- | --- | --- |
| `caller_identity` | 1 | 1 | 1 | 35s | 36s |
| `cks` (required) | 9 | 37 | 32 | 26m 24s | 28m 15s |
| `cks` (non-blocking `cluster_lifecycle`) | 1 | 7 | 6 | 13m 39s | 12m 23s |
| `networking` | 3 | 20 | 16 | 41s | 49s |
| `object_storage` | 13 | 66 | 56 | 3m 27s | 3m 33s |
| `inference` | 7 | 16 | 13 | 5m 15s | 11m 47s |
| `container_registry` | 9 | 28 | 24 | 3m 32s | 3m 41s |
| `iam` | 2 | 9 | 7 | Not yet measured | Not yet measured |

Sweeps took 26 to 35 seconds per suite.
Non-blocking runners for suites without non-blocking cases took under a minute.
Suites run in parallel, so CKS sets the release-PR acceptance time of about 27 minutes.
In #549, the Object Storage test job started 27 minutes after its sweep, so its wall time was longer than its runtime.

IAM live tests were added after the 0.29.0 release, so no release PR has run them yet.
Record their runtime from the next release PR.

### Opt-in cases

These cases are excluded from the CI baseline above:

| Case | Steps | Apply steps | Prerequisites |
| --- | --- | --- | --- |
| `TestInferenceHotLoadAcceptance` | 12 | 7 | `TF_ACC=1`, `INFR_HOTLOAD_ACCEPTANCE=1`, staging and checkpoint fixtures, and a GPU. |
