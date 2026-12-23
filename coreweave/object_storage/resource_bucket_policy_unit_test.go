package objectstorage_test

import (
	"net/http"
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"
)

const bucketPolicyTypeName = "coreweave_object_storage_bucket_policy"

// TestBucketPolicyFailedReadKeepsState calls the provider's read directly,
// without Terraform. A read that fails without proving the policy is gone
// must report an error and return the state it was given.
//
// Terraform keeps its saved state whenever a read reports an error, so
// TestObjectStorageBucketPolicyLifecycle can't see the state the provider
// returns in these cases.
func TestBucketPolicyFailedReadKeepsState(t *testing.T) {
	for _, test := range []struct {
		name string
		// breakRead makes the next policy read fail.
		breakRead func(t *testing.T, fake *fakeObjectStorage)
		// wantStatus is the status the fake answers that read with.
		wantStatus int
	}{
		{
			name: "denied read",
			breakRead: func(_ *testing.T, fake *fakeObjectStorage) {
				fake.failNext(opGetBucketPolicy, 1, http.StatusForbidden, "Forbidden", "AccessDenied")
			},
			wantStatus: http.StatusForbidden,
		},
		{
			// Only NoSuchBucketPolicy and NoSuchBucket prove the policy is
			// gone. Any other 404, such as one from a proxy, does not.
			name: "unexpected 404",
			breakRead: func(_ *testing.T, fake *fakeObjectStorage) {
				fake.failNext(opGetBucketPolicy, 1, http.StatusNotFound, "NotFound", "Not Found")
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "malformed remote policy",
			breakRead: func(t *testing.T, fake *fakeObjectStorage) {
				t.Helper()
				fake.setBucketPolicy(t, bucketPolicyTestBucket, `{"Version":`)
			},
			wantStatus: http.StatusOK,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)
			fake.addBucket(t, bucketPolicyTestBucket, testutil.AcceptanceTestZone, nil)
			fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestPolicy)

			server, err := provider.TestProtoV6ProviderFactories["coreweave"]()
			require.NoError(t, err)
			schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			require.NoError(t, err)
			requireNoDiagErrors(t, schemas.Diagnostics, "schema")
			providerConfig, err := tfprotov6.NewDynamicValue(schemas.Provider.ValueType(), nullAttributesOf(t, schemas.Provider.ValueType()))
			require.NoError(t, err)
			configured, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{Config: &providerConfig})
			require.NoError(t, err)
			requireNoDiagErrors(t, configured.Diagnostics, "configure")

			policySchema := schemas.ResourceSchemas[bucketPolicyTypeName]
			require.NotNil(t, policySchema)
			stateType := policySchema.ValueType()
			state := tftypes.NewValue(stateType, map[string]tftypes.Value{
				"bucket": tftypes.NewValue(tftypes.String, bucketPolicyTestBucket),
				"policy": tftypes.NewValue(tftypes.String, bucketPolicyTestPolicy),
			})
			currentState, err := tfprotov6.NewDynamicValue(stateType, state)
			require.NoError(t, err)

			test.breakRead(t, fake)
			read, err := server.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{
				TypeName:     bucketPolicyTypeName,
				CurrentState: &currentState,
			})
			require.NoError(t, err)

			require.True(t, diagsHaveErrors(read.Diagnostics), "the read reported no error")
			require.Equal(t, []int{test.wantStatus}, requestStatuses(fake.requests(), bucketPolicyTestBucket, opGetBucketPolicy))
			require.NotNil(t, read.NewState)
			newState, err := read.NewState.Unmarshal(stateType)
			require.NoError(t, err)
			require.True(t, state.Equal(newState), "the read returned state %s, want %s", newState, state)
		})
	}
}
