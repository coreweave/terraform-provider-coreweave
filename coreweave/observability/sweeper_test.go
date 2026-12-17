package observability_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	rpc "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	relay "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMain(m *testing.M) { resource.TestMain(m) }

var acceptanceSlug = regexp.MustCompile("^" + regexp.QuoteMeta(AcceptanceTestPrefix) + "[a-z0-9-]+-[0-9a-f]{6}$")

func init() {
	resource.AddTestSweepers(pipelineResourceName, &resource.Sweeper{Name: pipelineResourceName, F: relaySweeper(sweepPipelines)})
	for name, kind := range map[string]string{
		httpsEndpointResourceName: relay.ForwardingEndpointSpec_Https_case.String(),
		s3EndpointResourceName:    relay.ForwardingEndpointSpec_S3_case.String(),
	} {
		resource.AddTestSweepers(name, &resource.Sweeper{Name: name, Dependencies: []string{pipelineResourceName}, F: typedEndpointSweeper(kind)})
	}
}

func requireRelayEnvironment() error {
	for _, key := range []string{provider.CoreweaveApiEndpointEnvVar, provider.CoreweaveApiTokenEnvVar} {
		if os.Getenv(key) == "" {
			return fmt.Errorf("set %s for Telemetry Relay acceptance", key)
		}
	}
	return nil
}

func relaySweeper(sweep func(context.Context, *coreweave.Client, testutil.SweepRuntime) error) func(string) error {
	return func(zone string) error {
		if !strings.EqualFold(zone, testLabZoneSlug) {
			return fmt.Errorf("Telemetry Relay acceptance requires zone %q", testLabZoneSlug)
		}
		if err := requireRelayEnvironment(); err != nil {
			return err
		}
		runtime, err := testutil.SweepRuntimeFromEnv()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		client, err := provider.BuildClient(ctx, provider.CoreweaveProviderModel{}, "", "")
		if err != nil {
			return err
		}
		return sweep(ctx, client, runtime)
	}
}

func sweepPipelines(ctx context.Context, client *coreweave.Client, runtime testutil.SweepRuntime) error {
	// Concurrent connector changes can trigger a Kafka Connect rebalance.
	runtime.Parallelism = 1
	return testutil.Sweep(ctx, runtime, testutil.SweepConfig[*relay.ForwardingPipeline]{
		ResourceType: pipelineResourceName,
		List: func(ctx context.Context) ([]*relay.ForwardingPipeline, error) {
			result, err := client.ListPipelines(ctx, &rpc.ListPipelinesRequest{})
			return result.GetPipelines(), err
		},
		Name: func(p *relay.ForwardingPipeline) string { return p.GetRef().GetSlug() },
		Match: func(p *relay.ForwardingPipeline) bool {
			zones := p.GetSpec().GetZoneSlugs()
			return acceptanceSlug.MatchString(p.GetRef().GetSlug()) && len(zones) == 1 && zones[0] == testLabZoneSlug
		},
		CreatedAt: func(p *relay.ForwardingPipeline) *timestamppb.Timestamp { return p.GetStatus().GetCreatedAt() },
		Delete: func(ctx context.Context, p *relay.ForwardingPipeline) error {
			return observability.DeletePipelineAndWait(ctx, client, p.GetRef())
		},
	})
}

func typedEndpointSweeper(kind string) func(string) error {
	return relaySweeper(func(ctx context.Context, client *coreweave.Client, runtime testutil.SweepRuntime) error {
		// A young pipeline may still point at an old endpoint after the pipeline sweep.
		remaining, err := client.ListPipelines(ctx, &rpc.ListPipelinesRequest{})
		if err != nil {
			return err
		}
		referenced := make(map[string]bool, len(remaining.GetPipelines()))
		for _, p := range remaining.GetPipelines() {
			referenced[p.GetSpec().GetDestination().GetSlug()] = true
		}
		return testutil.Sweep(ctx, runtime, testutil.SweepConfig[*relay.ForwardingEndpoint]{
			ResourceType: kind,
			List: func(ctx context.Context) ([]*relay.ForwardingEndpoint, error) {
				result, err := client.ListEndpoints(ctx, &rpc.ListEndpointsRequest{})
				return result.GetEndpoints(), err
			},
			Name: func(e *relay.ForwardingEndpoint) string { return e.GetRef().GetSlug() },
			Match: func(e *relay.ForwardingEndpoint) bool {
				slug := e.GetRef().GetSlug()
				if !acceptanceSlug.MatchString(slug) || e.GetSpec().WhichConfig().String() != kind {
					return false
				}
				if referenced[slug] {
					slog.InfoContext(ctx, "skipping referenced endpoint", "slug", slug)
					return false
				}
				return true
			},
			CreatedAt: func(e *relay.ForwardingEndpoint) *timestamppb.Timestamp { return e.GetStatus().GetCreatedAt() },
			Delete: func(ctx context.Context, e *relay.ForwardingEndpoint) error {
				return observability.DeleteEndpointAndWait(ctx, client, e.GetRef())
			},
		})
	})
}
