package coreweave

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"buf.build/gen/go/coreweave/cks/connectrpc/go/v2/coreweave/cks/v1beta1/cksv1beta1connect"
	registryconnect "buf.build/gen/go/coreweave/container-registry-api/connectrpc/go/v2/coreweave/registry/v1alpha1/registryv1alpha1connect"
	"buf.build/gen/go/coreweave/cwobject/connectrpc/go/v2/cwobject/v1/cwobjectv1connect"
	"buf.build/gen/go/coreweave/directory/connectrpc/go/v2/coreweave/directory/v1alpha/directoryv1alphaconnect"
	"buf.build/gen/go/coreweave/inference/connectrpc/go/v2/coreweave/inference/v1alpha1/inferencev1alpha1connect"
	"buf.build/gen/go/coreweave/networking/connectrpc/go/v2/coreweave/networking/v1beta1/networkingv1beta1connect"
	"buf.build/gen/go/coreweave/sandbox/connectrpc/go/v2/coreweave/sandbox/v1/sandboxv1connect"
	"buf.build/gen/go/coreweave/telemetry-relay/connectrpc/go/v2/coreweave/telemetryrelay/svc/cluster/v1beta1/clusterv1beta1connect"
	"buf.build/gen/go/coreweave/workload-federation/connectrpc/go/v2/coreweave/workload_federation/control_plane/v1beta1/control_planev1beta1connect"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/coreweave/terraform-provider-coreweave/internal/auth"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

type ClientOptions struct {
	S3AttemptTimeout time.Duration
}

var nextClientIdentity atomic.Uint64

type cacheIdentityTokenSource interface {
	CacheIdentity() string
}

func tokenSourceCacheIdentity(source AccessTokenSource) string {
	if identified, ok := source.(cacheIdentityTokenSource); ok {
		if identity := identified.CacheIdentity(); identity != "" {
			return identity
		}
	}
	return fmt.Sprintf("%T:%d", source, nextClientIdentity.Add(1))
}

// NewClient constructs a client that resolves a token for each HTTP attempt.
func NewClient(endpoint string, s3Endpoint string, timeout time.Duration, tokenSource AccessTokenSource, userAgent string, interceptors ...connect.ClientInterceptor) (*Client, error) {
	return NewClientWithOptions(endpoint, s3Endpoint, timeout, tokenSource, userAgent, ClientOptions{}, interceptors...)
}

func NewClientWithOptions(
	endpoint string,
	s3Endpoint string,
	timeout time.Duration,
	tokenSource AccessTokenSource,
	userAgent string,
	options ClientOptions,
	interceptors ...connect.ClientInterceptor,
) (*Client, error) {
	rc := retryablehttp.NewClient()
	rc.HTTPClient.Timeout = timeout
	rc.RetryMax = 10
	rc.RetryWaitMin = 200 * time.Millisecond
	rc.RetryWaitMax = 5 * time.Second
	// Honor server retry delays and jitter the bounded exponential fallback.
	rc.Backoff = retryBackoff
	// Preserve the final API status, body, and headers when HTTP retries are exhausted.
	rc.ErrorHandler = retryErrorHandler
	// Retry transient transport failures, rate limits with Retry-After, and HTTP 502/503/504.
	rc.CheckRetry = RetryPolicy

	authenticatedTransport, err := auth.NewTransport(rc.HTTPClient.Transport, tokenSource, endpoint)
	if err != nil {
		return nil, err
	}
	rc.HTTPClient.Transport = authenticatedTransport

	c := rc.StandardClient()
	authenticatedInterceptors := append([]connect.ClientInterceptor{auth.NewConnectErrorInterceptor()}, interceptors...)
	// List operations and large API objects can exceed the transport's default read limit.
	rpcClient := connect.NewClient(connecthttp.NewTransport(c, endpoint, connecthttp.WithReadMaxBytes(0)), authenticatedInterceptors...)

	return &Client{
		ContainerRegistry:           registryconnect.NewRegistryServiceClient(rpcClient),
		ClusterServiceClient:        cksv1beta1connect.NewClusterServiceClient(rpcClient),
		VPCServiceClient:            networkingv1beta1connect.NewVPCServiceClient(rpcClient),
		SandboxRunnerManagement:     sandboxv1connect.NewRunnerManagementServiceClient(rpcClient),
		WFControlPlaneServiceClient: control_planev1beta1connect.NewWFControlPlaneServiceClient(rpcClient),
		CWObjectClient:              cwobjectv1connect.NewCWObjectClient(rpcClient),
		Directory:                   directoryv1alphaconnect.NewDirectoryServiceClient(rpcClient),
		TelemetryRelayServiceClient: clusterv1beta1connect.NewTelemetryRelayServiceClient(rpcClient),
		Inference: &InferenceClient{
			HotLoadServiceClient:       inferencev1alpha1connect.NewHotLoadServiceClient(rpcClient),
			DeploymentServiceClient:    inferencev1alpha1connect.NewDeploymentServiceClient(rpcClient),
			CapacityClaimServiceClient: inferencev1alpha1connect.NewCapacityClaimServiceClient(rpcClient),
			GatewayServiceClient:       inferencev1alpha1connect.NewGatewayServiceClient(rpcClient),
		},
		apiEndpoint:      endpoint,
		httpClient:       c,
		s3Endpoint:       s3Endpoint,
		s3AttemptTimeout: options.S3AttemptTimeout,
		s3CacheIdentity:  tokenSourceCacheIdentity(tokenSource),
		userAgent:        userAgent,
	}, nil
}

// InferenceClient groups all inference service clients.
type InferenceClient struct {
	inferencev1alpha1connect.HotLoadServiceClient
	inferencev1alpha1connect.DeploymentServiceClient
	inferencev1alpha1connect.CapacityClaimServiceClient
	inferencev1alpha1connect.GatewayServiceClient
}

type Client struct {
	ContainerRegistry registryconnect.RegistryServiceClient
	cksv1beta1connect.ClusterServiceClient
	networkingv1beta1connect.VPCServiceClient
	control_planev1beta1connect.WFControlPlaneServiceClient
	cwobjectv1connect.CWObjectClient
	clusterv1beta1connect.TelemetryRelayServiceClient

	Inference               *InferenceClient
	SandboxRunnerManagement sandboxv1connect.RunnerManagementServiceClient
	Directory               directoryv1alphaconnect.DirectoryServiceClient

	apiEndpoint      string
	httpClient       *http.Client
	s3Endpoint       string
	s3AttemptTimeout time.Duration
	s3HTTPTransport  http.RoundTripper
	s3Retryer        func() aws.Retryer
	s3Now            func() time.Time
	s3CacheIdentity  string
	userAgent        string

	instanceState sync.Map
}

// InstanceState returns the value stored under key, first storing the result
// of create if there is none. The provider builds a client each time it is
// configured, so the value is shared by the operations of one provider
// instance and never by another instance, such as one in a later Terraform
// run.
func (c *Client) InstanceState(key any, create func() any) any {
	if value, ok := c.instanceState.Load(key); ok {
		return value
	}
	value, _ := c.instanceState.LoadOrStore(key, create())
	return value
}

func IsNotFoundError(err error) bool {
	var connectErr *connect.Error
	return errors.As(err, &connectErr) && connectErr.Code() == connect.CodeNotFound
}

// HandleAPIError preserves API summaries, wrapping context, and structured error information.
func HandleAPIError(ctx context.Context, err error, diagnostics *diag.Diagnostics) {
	var details diag.Diagnostics
	handleAPIError(ctx, err, &details)
	var apiErr *connect.Error
	if !errors.As(err, &apiErr) {
		diagnostics.Append(details...)
		return
	}
	contextMessages := []string{}
	if err.Error() != apiErr.Error() {
		contextMessages = append(contextMessages, err.Error())
	}
	for _, detail := range apiErr.Details() {
		value, valueErr := connectproto.UnmarshalErrorDetail(detail)
		if valueErr != nil {
			continue
		}
		if info, ok := value.(*errdetails.ErrorInfo); ok {
			if info.Reason != "" {
				contextMessages = append(contextMessages, "Reason: "+info.Reason)
			}
			if etag := info.Metadata["current_etag"]; etag != "" {
				contextMessages = append(contextMessages, "Current etag: "+etag)
			}
		}
	}
	for _, detail := range details {
		message := detail.Detail()
		if len(contextMessages) != 0 {
			message = strings.Join(contextMessages, "\n") + "\n" + message
		}
		diagnostics.AddError(detail.Summary(), message)
	}
}

// handleAPIError maps API status codes and their service-specific details to diagnostics.
//
//nolint:gocyclo
func handleAPIError(ctx context.Context, err error, diagnostics *diag.Diagnostics) {
	// Check if the error is a ConnectRPC error
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		tflog.Error(ctx, "unexpected error", map[string]interface{}{
			"error": err,
		})
		diagnostics.AddError(
			"Unexpected Error",
			fmt.Sprintf("An unexpected error occurred: %q. Please check the provider logs for more details.", err.Error()),
		)
		return
	}

	details := connectErr.Details()

	//nolint:exhaustive
	switch connectErr.Code() {
	case connect.CodeNotFound:
		for _, d := range details {
			msg, valueErr := connectproto.UnmarshalErrorDetail(d)
			if valueErr != nil {
				diagnostics.AddError(connectErr.Error(), connectErr.Message())
				break
			}
			if notFound, ok := msg.(*errdetails.ResourceInfo); ok {
				diagnostics.AddError(
					"Not Found",
					fmt.Sprintf("%s '%s' not found: %s", notFound.ResourceType, notFound.ResourceName, notFound.Description),
				)
				break
			}

			diagnostics.AddError(connectErr.Error(), connectErr.Message())
		}
	case connect.CodeAlreadyExists:
		for _, d := range details {
			msg, valueErr := connectproto.UnmarshalErrorDetail(d)
			if valueErr != nil {
				diagnostics.AddError(connectErr.Error(), connectErr.Message())
				break
			}
			if alreadyExists, ok := msg.(*errdetails.ResourceInfo); ok {
				diagnostics.AddError(
					"Already Exists",
					fmt.Sprintf("%s '%s' already exists: %s", alreadyExists.ResourceType, alreadyExists.ResourceName, alreadyExists.Description),
				)
				break
			}

			diagnostics.AddError(connectErr.Error(), connectErr.Message())
		}
	case connect.CodeFailedPrecondition:
		for _, d := range details {
			msg, valueErr := connectproto.UnmarshalErrorDetail(d)
			if valueErr != nil {
				diagnostics.AddError(connectErr.Error(), connectErr.Message())
				break
			}
			if precondition, ok := msg.(*errdetails.PreconditionFailure); ok {
				for _, violation := range precondition.Violations {
					diagnostics.AddError(
						"Failed Precondition",
						violation.Type+": "+violation.Description,
					)
				}
				break
			}

			diagnostics.AddError(connectErr.Error(), connectErr.Message())
		}

	case connect.CodeInvalidArgument:
		for _, d := range details {
			msg, valueErr := connectproto.UnmarshalErrorDetail(d)
			if valueErr != nil {
				diagnostics.AddError(connectErr.Error(), connectErr.Message())
				break
			}
			if badRequest, ok := msg.(*errdetails.BadRequest); ok {
				for _, field := range badRequest.FieldViolations {
					diagnostics.AddError(
						"Bad Request",
						field.Field+": "+field.Description,
					)
				}
				break
			}

			diagnostics.AddError(connectErr.Error(), connectErr.Message())
		}

	case connect.CodeUnauthenticated:
		diagnostics.AddError(
			"Unauthenticated",
			connectErr.Error(),
		)

	case connect.CodeCanceled:
		diagnostics.AddError(
			"Request Canceled",
			connectErr.Error(),
		)

	case connect.CodeDeadlineExceeded:
		diagnostics.AddError(
			"Request Timed Out",
			connectErr.Error(),
		)

	case connect.CodeUnavailable:
		diagnostics.AddError(
			"Service Unavailable",
			connectErr.Error(),
		)

	case connect.CodeUnimplemented:
		diagnostics.AddError(
			"API Not Available",
			fmt.Sprintf("The requested API is not implemented or is not enabled for this organization: %s. Contact CoreWeave support to enable it for your organization.", connectErr.Error()),
		)

	case connect.CodePermissionDenied:
		diagnostics.AddError(
			"Unauthorized",
			connectErr.Error(),
		)

	case connect.CodeResourceExhausted:
		for _, d := range details {
			msg, valueErr := connectproto.UnmarshalErrorDetail(d)
			if valueErr != nil {
				diagnostics.AddError(connectErr.Error(), connectErr.Message())
				break
			}
			if quotaFailure, ok := msg.(*errdetails.QuotaFailure); ok {
				for _, violation := range quotaFailure.Violations {
					diagnostics.AddError(
						"Quota Exceeded",
						violation.Subject+": "+violation.Description,
					)
				}
				break
			}

			diagnostics.AddError(connectErr.Error(), connectErr.Message())
		}

	default:
		// Log and return a generic internal error for unexpected cases
		tflog.Error(ctx, "unexpected error code", map[string]interface{}{
			"code":    connectErr.Code(),
			"message": connectErr.Message(),
		})
		diagnostics.AddError(
			"Internal Error",
			fmt.Sprintf("An unexpected server error occurred: %q. Please check the provider logs for more details.", err.Error()),
		)
	}

	// safeguard for any buggy case statements
	if !diagnostics.HasError() {
		diagnostics.AddError(connectErr.Error(), connectErr.Message())
	}
}
