package observability_test

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"connectrpc.com/connect/v2"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	endpointops "github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/endpoint"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/testfixture"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"golang.org/x/sync/errgroup"
)

func TestMain(m *testing.M) {
	resource.TestMain(m)
}

func init() {
	resource.AddTestSweepers(testfixture.PipelineResourceName, &resource.Sweeper{
		Name:         testfixture.PipelineResourceName,
		Dependencies: []string{},
		F: func(r string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()

			testfixture.SetAccEnvDefaults()
			client, err := provider.BuildClient(ctx, provider.CoreweaveProviderModel{}, "", "")
			if err != nil {
				return fmt.Errorf("failed to build client: %w", err)
			}

			listResp, err := client.ListPipelines(ctx, &clusterv1beta1.ListPipelinesRequest{})
			if err != nil {
				return fmt.Errorf("failed to list forwarding pipelines: %w", err)
			}

			streamPrefixes := make([]string, len(metricsStreams)+len(logsStreams))
			copy(streamPrefixes, metricsStreams)
			copy(streamPrefixes[len(metricsStreams):], logsStreams)

			prefixPattern := fmt.Sprintf(`^((%s)-)?%s`, strings.Join(streamPrefixes, "|"), testfixture.AcceptanceTestPrefix)
			prefixMatcher := regexp.MustCompile(prefixPattern)

			for _, pipeline := range listResp.GetPipelines() {
				if !prefixMatcher.MatchString(pipeline.Ref.Slug) {
					log.Printf("skipping forwarding pipeline %q because it does not match regular expression %q", pipeline.Ref.Slug, prefixMatcher)
					continue
				}

				if testutil.SweepDryRun() {
					log.Printf("skipping forwarding pipeline %q because of dry-run mode", pipeline.Ref.Slug)
					continue
				}

				log.Printf("sweeping forwarding pipeline %q", pipeline.Ref.Slug)

				deleteCtx, deleteCancel := context.WithTimeout(ctx, 5*time.Minute)
				defer deleteCancel()

				if _, err := client.DeletePipeline(deleteCtx, &clusterv1beta1.DeletePipelineRequest{
					Ref: pipeline.Ref,
				}); err != nil {
					if connect.CodeOf(err) == connect.CodeNotFound {
						log.Printf("forwarding pipeline %q already deleted", pipeline.Ref.Slug)
						continue
					}
					return fmt.Errorf("failed to delete forwarding pipeline %q: %w", pipeline.Ref.Slug, err)
				}

				// Wait for deletion to complete
				waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Minute)
				defer waitCancel()

				ticker := time.NewTicker(5 * time.Second)
				defer ticker.Stop()

				for {
					select {
					case <-waitCtx.Done():
						return fmt.Errorf("timeout waiting for forwarding pipeline %q to be deleted: %w", pipeline.Ref.Slug, waitCtx.Err())
					case <-ticker.C:
						_, err := client.GetPipeline(waitCtx, &clusterv1beta1.GetPipelineRequest{
							Ref: pipeline.Ref,
						})
						if connect.CodeOf(err) == connect.CodeNotFound {
							log.Printf("forwarding pipeline %q successfully deleted", pipeline.Ref.Slug)
							goto nextPipeline
						}
						if err != nil {
							return fmt.Errorf("error checking forwarding pipeline %q deletion status: %w", pipeline.Ref.Slug, err)
						}
					}
				}
			nextPipeline:
			}

			return nil
		},
	})
}

func init() {
	resource.AddTestSweepers(testfixture.HTTPSEndpointResourceName, &resource.Sweeper{
		Name:         testfixture.HTTPSEndpointResourceName,
		Dependencies: []string{testfixture.PipelineResourceName},
		F: func(r string) error {
			testfixture.SetAccEnvDefaults()
			return typedEndpointSweeper(typesv1beta1.ForwardingEndpointSpec_Https_case.String())(r)
		},
	})
}

func init() {
	resource.AddTestSweepers(testfixture.S3EndpointResourceName, &resource.Sweeper{
		Name:         testfixture.S3EndpointResourceName,
		Dependencies: []string{testfixture.PipelineResourceName},
		F: func(r string) error {
			testfixture.SetAccEnvDefaults()
			return typedEndpointSweeper(typesv1beta1.ForwardingEndpointSpec_S3_case.String())(r)
		},
	})
}

const (
	sweeperTimeout = 30 * time.Minute
)

// Sweeps an endpoint, observing standard rules for when to skip and log, and polling until the endpoint is deleted.
func sweepEndpoint(ctx context.Context, client *coreweave.Client, endpoint *typesv1beta1.ForwardingEndpoint) error {
	ref := endpoint.GetRef()
	logger := slog.Default().With("slug", ref.GetSlug(), "type", endpoint.GetSpec().WhichConfig().String())

	if !strings.HasPrefix(ref.GetSlug(), testfixture.AcceptanceTestPrefix) {
		logger.InfoContext(ctx, "skipping endpoint sweep", "reason", "does not match acceptance test prefix", "prefix", testfixture.AcceptanceTestPrefix)
		return nil
	}

	// This skip clause should be the last one evaluated, so that when dry-run mode is disabled, the set of endpoints logged here == the set of endpoints actually swept.
	if testutil.SweepDryRun() {
		logger.InfoContext(ctx, "skipping endpoint sweep", "reason", "dry-run mode is enabled")
		return nil
	}

	logger.InfoContext(ctx, "sweeping endpoint")
	if err := endpointops.DeleteEndpointAndWait(ctx, client, ref); err != nil {
		return err
	}

	return nil
}

// typedEndpointSweeper returns a function that sweeps all endpoints of a given type.
// This may be reused for endpoints of different types to implement discrete sweepers for each resource.
func typedEndpointSweeper(specType string) func(string) error {
	return func(_ string) error {
		testfixture.SetAccEnvDefaults()
		ctx, cancel := context.WithTimeout(context.Background(), sweeperTimeout)
		defer cancel()

		// Cancel the context for everything if an err occurs in the errgroup; this allows any one failure to break the entire operation.
		eg, ctx := errgroup.WithContext(ctx)

		client, err := provider.BuildClient(ctx, provider.CoreweaveProviderModel{}, "", "")
		if err != nil {
			return fmt.Errorf("failed to build client: %w", err)
		}

		parallelism := 10

		endpoints := make(chan *typesv1beta1.ForwardingEndpoint, parallelism)
		// Run producer in a goroutine, so the errgroup can handle all error propagation.
		eg.Go(func() error {
			defer close(endpoints) // Producer must close the channel when done; this forces all downstream goroutines to break their loops or die.
			listResp, err := client.ListEndpoints(ctx, &clusterv1beta1.ListEndpointsRequest{})
			if err != nil {
				return fmt.Errorf("failed to list endpoints: %w", err)
			}
			for _, endpoint := range listResp.Endpoints {
				if endpoint.GetSpec().WhichConfig().String() != specType {
					continue
				}
				if !strings.HasPrefix(endpoint.GetRef().GetSlug(), testfixture.AcceptanceTestPrefix) {
					continue
				}
				select {
				case <-ctx.Done(): // Context being done indicates an error; break the loop and close the channel.
					return ctx.Err()
				case endpoints <- endpoint:
				}
			}
			return nil
		})

		for range parallelism {
			eg.Go(func() error {
				for toDelete := range endpoints {
					if err := sweepEndpoint(ctx, client, toDelete); err != nil {
						return err
					}
				}
				return nil
			})
		}

		return eg.Wait()
	}
}
