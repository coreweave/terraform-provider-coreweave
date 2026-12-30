package objectstorage_test

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"

	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	lifecycleConfigTestBucket         = "tf-acc-objs-bucket-lifecycle-config"
	lifecycleConfigTestResource       = "coreweave_object_storage_bucket_lifecycle_configuration.test"
	lifecycleConfigTestBucketResource = "coreweave_object_storage_bucket.test_bucket"
	// lifecycleConfigTestLegacyPrefixAttr is the deprecated rule-level
	// prefix of the first rule.
	lifecycleConfigTestLegacyPrefixAttr = "rule.0.prefix"

	// lifecycleRuleEnabled is the status of a lifecycle rule that S3 applies.
	lifecycleRuleEnabled = "Enabled"
)

// sentLifecycleRule is the part of a lifecycle rule these tests read from an
// S3 lifecycle configuration document. A pointer is nil when the document
// leaves the element out.
type sentLifecycleRule struct {
	ID     string `xml:"ID"`
	Status string `xml:"Status"`
	// LegacyPrefix is the deprecated rule-level prefix, which CoreWeave AI
	// Object Storage rejects. The provider must never send it, so the
	// expected rules leave it nil.
	LegacyPrefix       *string `xml:"Prefix"`
	FilterPrefix       *string `xml:"Filter>Prefix"`
	ExpirationDays     *int32  `xml:"Expiration>Days"`
	AbortUploadsInDays *int32  `xml:"AbortIncompleteMultipartUpload>DaysAfterInitiation"`
}

// parseLifecycleRules reads the rules of an S3 lifecycle configuration
// document, in document order.
func parseLifecycleRules(document string) ([]sentLifecycleRule, error) {
	var configuration struct {
		XMLName xml.Name            `xml:"LifecycleConfiguration"`
		Rules   []sentLifecycleRule `xml:"Rule"`
	}
	if err := xml.Unmarshal([]byte(document), &configuration); err != nil {
		return nil, fmt.Errorf("lifecycle configuration %q is not XML: %w", document, err)
	}

	return configuration.Rules, nil
}

// TestObjectStorageBucketLifecycleConfigurationLifecycle runs a bucket
// lifecycle configuration through Terraform against the local S3 fake.
//
// Propagation delays stay covered by
// resource_bucket_lifecycle_inventory_convergence_unit_test.go, and readback
// timeouts by resource_bucket_convergence_boundary_unit_test.go.
func TestObjectStorageBucketLifecycleConfigurationLifecycle(t *testing.T) {
	fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)

	// steps tracks the requests of the current step, so a step's checks
	// count only its own requests.
	steps := &fakeS3Steps{fake: fake}
	// checkStepRequests checks the PutBucketLifecycleConfiguration requests
	// the current step sent, and that the fake stores rules after it. Every
	// write must address the bucket, carry exactly rules and succeed.
	checkStepRequests := func(rules []sentLifecycleRule, wantPuts int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			puts := 0
			for _, request := range steps.requests() {
				if request.Operation != opPutBucketLifecycleConfiguration {
					continue
				}
				puts++
				if request.Bucket != lifecycleConfigTestBucket {
					return fmt.Errorf("PutBucketLifecycleConfiguration addressed bucket %q, want %q", request.Bucket, lifecycleConfigTestBucket)
				}
				sent, err := parseLifecycleRules(request.Body)
				if err != nil {
					return fmt.Errorf("PutBucketLifecycleConfiguration body: %w", err)
				}
				if !reflect.DeepEqual(sent, rules) {
					return fmt.Errorf("PutBucketLifecycleConfiguration sent the rules in %q, want %s", request.Body, describeLifecycleRules(rules))
				}
				if request.Status != http.StatusOK {
					return fmt.Errorf("PutBucketLifecycleConfiguration returned %d, want %d", request.Status, http.StatusOK)
				}
			}
			if puts != wantPuts {
				return fmt.Errorf("PutBucketLifecycleConfiguration requests in this step = %d, want %d", puts, wantPuts)
			}

			stored, exists := fake.bucket(lifecycleConfigTestBucket)
			if !exists {
				return fmt.Errorf("bucket %q is missing from the fake", lifecycleConfigTestBucket)
			}
			storedRules, err := parseLifecycleRules(stored.lifecycle)
			if err != nil {
				return fmt.Errorf("stored lifecycle configuration: %w", err)
			}
			if !reflect.DeepEqual(storedRules, rules) {
				return fmt.Errorf("stored lifecycle configuration = %q, want %s", stored.lifecycle, describeLifecycleRules(rules))
			}
			return nil
		}
	}
	// lifecycleStep applies lifecycle rules. createLifecycleTestStep renders
	// the bucket and its lifecycle configuration, and checks every rule in
	// state.
	bucket := objectstorage.BucketResourceModel{
		Name: types.StringValue(lifecycleConfigTestBucket),
		Zone: types.StringValue(testutil.AcceptanceTestZone),
		Tags: types.MapNull(types.StringType),
	}
	lifecycleStep := func(name string, rules []objectstorage.LifecycleRuleModel, planChecks []plancheck.PlanCheck, checks ...resource.TestCheckFunc) resource.TestStep {
		return steps.inStep(createLifecycleTestStep(t.Context(), t, lifecycleTestConfig{
			name:         name,
			resourceName: "test",
			bucket:       bucket,
			rules:        rules,
			configPlanChecks: resource.ConfigPlanChecks{
				PreApply: planChecks,
			},
		}), nil, checks...)
	}
	// expectActions expects the plan to hold these actions for the lifecycle
	// configuration and for its bucket.
	expectActions := func(lifecycle, bucket plancheck.ResourceActionType) []plancheck.PlanCheck {
		return []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(lifecycleConfigTestResource, lifecycle),
			plancheck.ExpectResourceAction(lifecycleConfigTestBucketResource, bucket),
		}
	}

	// The two rules differ in ID, filter and action, so a check can tell
	// which of them a document holds.
	expireLogs := objectstorage.LifecycleRuleModel{
		ID:         types.StringValue("expire-logs"),
		Status:     types.StringValue(lifecycleRuleEnabled),
		Filter:     &objectstorage.FilterModel{Prefix: types.StringValue("logs/")},
		Expiration: &objectstorage.ExpirationModel{Days: types.Int32Value(30)},
	}
	abortUploads := objectstorage.LifecycleRuleModel{
		ID:                       types.StringValue("abort-uploads"),
		Status:                   types.StringValue(lifecycleRuleEnabled),
		Filter:                   &objectstorage.FilterModel{Prefix: types.StringValue("uploads/")},
		AbortIncompleteMultipart: &objectstorage.AbortIncompleteMultipartModel{DaysAfterInitiation: types.Int32Value(7)},
	}
	// expireArchivedLogs is expireLogs with another filter and another
	// expiration action.
	expireArchivedLogs := objectstorage.LifecycleRuleModel{
		ID:         types.StringValue("expire-logs"),
		Status:     types.StringValue(lifecycleRuleEnabled),
		Filter:     &objectstorage.FilterModel{Prefix: types.StringValue("logs/archive/")},
		Expiration: &objectstorage.ExpirationModel{Days: types.Int32Value(60)},
	}

	sentExpireLogs := sentLifecycleRule{ID: "expire-logs", Status: lifecycleRuleEnabled, FilterPrefix: new("logs/"), ExpirationDays: new(int32(30))}
	sentAbortUploads := sentLifecycleRule{ID: "abort-uploads", Status: lifecycleRuleEnabled, FilterPrefix: new("uploads/"), AbortUploadsInDays: new(int32(7))}
	sentExpireArchivedLogs := sentLifecycleRule{ID: "expire-logs", Status: lifecycleRuleEnabled, FilterPrefix: new("logs/archive/"), ExpirationDays: new(int32(60))}

	// remoteExpiration is expireArchivedLogs after its expiration was
	// changed outside Terraform.
	const remoteExpiration = `<LifecycleConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ID>expire-logs</ID><Status>Enabled</Status><Filter><Prefix>logs/archive/</Prefix></Filter><Expiration><Days>90</Days></Expiration></Rule></LifecycleConfiguration>`
	sentRemoteExpiration := sentLifecycleRule{ID: "expire-logs", Status: lifecycleRuleEnabled, FilterPrefix: new("logs/archive/"), ExpirationDays: new(int32(90))}

	// expireArchivedLogsWithLegacyPrefix adds the deprecated rule-level
	// prefix to expireArchivedLogs. The provider keeps it in state and never
	// sends it, so the rule it sends is still sentExpireArchivedLogs.
	expireArchivedLogsWithLegacyPrefix := expireArchivedLogs
	expireArchivedLogsWithLegacyPrefix.Prefix = types.StringValue("legacy/")

	// importStep imports the lifecycle configuration by bucket name. Import
	// knows only the name, so the rule in the imported state comes from the
	// fake. ImportStateVerify also compares it with the state the earlier
	// steps left, apart from the ignored attributes.
	importStep := func(ignore ...string) resource.TestStep {
		return resource.TestStep{
			PreConfig:                            steps.begin,
			ResourceName:                         lifecycleConfigTestResource,
			ImportState:                          true,
			ImportStateId:                        lifecycleConfigTestBucket,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "bucket",
			ImportStateVerifyIgnore:              ignore,
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if len(states) != 1 {
					return fmt.Errorf("imported resources = %d, want 1", len(states))
				}
				attributes := states[0].Attributes
				for attribute, want := range map[string]string{
					"bucket":                 lifecycleConfigTestBucket,
					"rule.#":                 "1",
					"rule.0.id":              "expire-logs",
					"rule.0.status":          lifecycleRuleEnabled,
					"rule.0.filter.prefix":   "logs/archive/",
					"rule.0.expiration.days": "60",
				} {
					if got := attributes[attribute]; got != want {
						return fmt.Errorf("imported %s = %q, want %q", attribute, got, want)
					}
				}
				// S3 holds no rule-level prefix, so import can't read one.
				if got, present := attributes[lifecycleConfigTestLegacyPrefixAttr]; present {
					return fmt.Errorf("imported %s = %q, want no value", lifecycleConfigTestLegacyPrefixAttr, got)
				}
				// Import only reads.
				return checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 0)(nil)
			},
		}
	}

	// lifecycleRequests returns the current step's requests for operation
	// on the bucket.
	lifecycleRequests := func(operation string) []fakeS3Request {
		var requests []fakeS3Request
		for _, request := range steps.requests() {
			if request.Bucket == lifecycleConfigTestBucket && request.Operation == operation {
				requests = append(requests, request)
			}
		}

		return requests
	}
	// checkRemoved checks that the lifecycle configuration is gone from
	// state and from the fake, that the current step wrote no rules, and
	// that the bucket is still in state and in the fake.
	checkRemoved := func(state *terraform.State) error {
		if _, inState := state.RootModule().Resources[lifecycleConfigTestResource]; inState {
			return fmt.Errorf("%s is still in state", lifecycleConfigTestResource)
		}
		if _, inState := state.RootModule().Resources[lifecycleConfigTestBucketResource]; !inState {
			return fmt.Errorf("%s is missing from state", lifecycleConfigTestBucketResource)
		}
		if got := len(lifecycleRequests(opPutBucketLifecycleConfiguration)); got != 0 {
			return fmt.Errorf("PutBucketLifecycleConfiguration requests in this step = %d, want 0", got)
		}
		if got := len(lifecycleRequests(opDeleteBucket)); got != 0 {
			return fmt.Errorf("DeleteBucket requests in this step = %d, want 0", got)
		}
		stored, exists := fake.bucket(lifecycleConfigTestBucket)
		if !exists {
			return fmt.Errorf("bucket %q is missing from the fake", lifecycleConfigTestBucket)
		}
		if stored.lifecycle != "" {
			return fmt.Errorf("stored lifecycle configuration = %q, want none", stored.lifecycle)
		}
		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			lifecycleStep("apply two rules", []objectstorage.LifecycleRuleModel{expireLogs, abortUploads},
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionCreate),
				checkStepRequests([]sentLifecycleRule{sentExpireLogs, sentAbortUploads}, 1),
			),
			// One write replaces the whole configuration: it carries the
			// changed rule and leaves the removed rule out.
			lifecycleStep("change one rule and remove the other", []objectstorage.LifecycleRuleModel{expireArchivedLogs},
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop),
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 1),
			),
			// The unchanged configuration refreshes to the surviving rule,
			// plans no changes and writes nothing.
			lifecycleStep("refresh a matching configuration", []objectstorage.LifecycleRuleModel{expireArchivedLogs},
				[]plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 0),
				func(_ *terraform.State) error {
					got := requestStatuses(steps.requests(), lifecycleConfigTestBucket, opGetBucketLifecycleConfiguration)
					if len(got) == 0 || slices.ContainsFunc(got, func(status int) bool { return status != http.StatusOK }) {
						return fmt.Errorf("GetBucketLifecycleConfiguration statuses during refresh = %v, want only %d", got, http.StatusOK)
					}
					return nil
				},
			),
			{
				// A rule changed outside Terraform is drift. Refresh alone
				// stores the remote rule in state and writes nothing, so the
				// plan that follows isn't empty.
				PreConfig: func() {
					steps.begin()
					fake.setBucketLifecycle(t, lifecycleConfigTestBucket, remoteExpiration)
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lifecycleConfigTestResource, "rule.0.expiration.days", "90"),
					checkStepRequests([]sentLifecycleRule{sentRemoteExpiration}, 0),
				),
			},
			// The unchanged configuration then plans an update, and
			// applying it writes the configured rule back.
			lifecycleStep("correct a remotely changed rule", []objectstorage.LifecycleRuleModel{expireArchivedLogs},
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop),
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 1),
			),
			importStep(),
			// A rule-level prefix is deprecated. Adding it to the
			// configuration is a change, so the provider writes the rule
			// again, without the prefix, and keeps the prefix in state.
			lifecycleStep("add a legacy prefix to the rule", []objectstorage.LifecycleRuleModel{expireArchivedLogsWithLegacyPrefix},
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop),
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 1),
			),
			// A refresh keeps the legacy prefix in state, although S3
			// doesn't return it, so the configuration still matches.
			lifecycleStep("refresh a rule with a legacy prefix", []objectstorage.LifecycleRuleModel{expireArchivedLogsWithLegacyPrefix},
				[]plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 0),
			),
			// Import has no earlier state to take the legacy prefix from,
			// so the imported rule has none. Every other attribute matches
			// the state.
			importStep(lifecycleConfigTestLegacyPrefixAttr),
			{
				// A configuration deleted outside Terraform answers
				// NoSuchLifecycleConfiguration. Refresh alone drops it from
				// state and writes nothing, so the plan that follows isn't
				// empty.
				PreConfig: func() {
					steps.begin()
					fake.setBucketLifecycle(t, lifecycleConfigTestBucket, "")
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkRemoved,
					func(_ *terraform.State) error {
						reads := lifecycleRequests(opGetBucketLifecycleConfiguration)
						if len(reads) == 0 {
							return fmt.Errorf("GetBucketLifecycleConfiguration requests during refresh = 0, want at least 1")
						}
						for _, read := range reads {
							if read.Status != http.StatusNotFound || read.ErrorCode != objectstorage.ErrNoSuchLifecycleConfiguration {
								return fmt.Errorf("GetBucketLifecycleConfiguration returned %d %q, want %d %q", read.Status, read.ErrorCode, http.StatusNotFound, objectstorage.ErrNoSuchLifecycleConfiguration)
							}
						}
						if got := len(lifecycleRequests(opDeleteBucketLifecycle)); got != 0 {
							return fmt.Errorf("DeleteBucketLifecycle requests during refresh = %d, want 0", got)
						}
						return nil
					},
				),
			},
			// The unchanged configuration then plans a create, and applying
			// it writes the rule again.
			lifecycleStep("create a configuration deleted outside Terraform", []objectstorage.LifecycleRuleModel{expireArchivedLogsWithLegacyPrefix},
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionNoop),
				checkStepRequests([]sentLifecycleRule{sentExpireArchivedLogs}, 1),
			),
			// Removing the lifecycle configuration from the Terraform
			// configuration destroys it with one DeleteBucketLifecycle. The
			// bucket stays, in state and in the fake.
			steps.inStep(createBucketTestStep(t.Context(), t, bucketTestStep{
				TestName:     "destroy the lifecycle configuration and keep the bucket",
				ResourceName: "test_bucket",
				Bucket:       bucket,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: expectActions(plancheck.ResourceActionDestroy, plancheck.ResourceActionNoop),
				},
			}), nil,
				checkRemoved,
				func(_ *terraform.State) error {
					deletes := lifecycleRequests(opDeleteBucketLifecycle)
					if len(deletes) != 1 {
						return fmt.Errorf("DeleteBucketLifecycle requests in this step = %d, want 1", len(deletes))
					}
					if deletes[0].Status != http.StatusNoContent {
						return fmt.Errorf("DeleteBucketLifecycle returned %d, want %d", deletes[0].Status, http.StatusNoContent)
					}
					return nil
				},
			),
		},
	})

	// The test's final destroy removes the bucket. The lifecycle
	// configuration was already destroyed, so it sends no second delete.
	if _, exists := fake.bucket(lifecycleConfigTestBucket); exists {
		t.Errorf("bucket %q is still in the fake after the final destroy", lifecycleConfigTestBucket)
	}
	if got := fake.count(opDeleteBucketLifecycle); got != 1 {
		t.Errorf("DeleteBucketLifecycle requests in the whole test = %d, want 1", got)
	}
}

// describeLifecycleRules renders rules for an error message, with the values
// their pointers hold.
func describeLifecycleRules(rules []sentLifecycleRule) string {
	described := make([]string, 0, len(rules))
	for _, rule := range rules {
		described = append(described, fmt.Sprintf("{ID:%s Status:%s LegacyPrefix:%s FilterPrefix:%s ExpirationDays:%s AbortUploadsInDays:%s}",
			rule.ID, rule.Status, describePointer(rule.LegacyPrefix), describePointer(rule.FilterPrefix), describePointer(rule.ExpirationDays), describePointer(rule.AbortUploadsInDays)))
	}

	return fmt.Sprintf("%v", described)
}

// describePointer renders the value a pointer holds, or "none" for nil.
func describePointer[T any](pointer *T) string {
	if pointer == nil {
		return "none"
	}

	return fmt.Sprint(*pointer)
}
