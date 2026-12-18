package coreweave_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
)

const retryTestToken = "test-token"

func TestDeploymentWriteRetries(t *testing.T) {
	t.Parallel()
	const retryAfter = "Retry-After"
	for name, tc := range map[string]struct {
		status   int
		hint     string
		failures int
		attempts int
		wantCode connect.Code
		optOut   bool
	}{
		"temporary rate limit":         {status: http.StatusTooManyRequests, hint: "0", failures: 1, attempts: 2},
		"quota exhaustion":             {status: http.StatusTooManyRequests, failures: 1, attempts: 1, wantCode: connect.CodeResourceExhausted},
		"internal API failure":         {status: http.StatusInternalServerError, failures: 1, attempts: 1, wantCode: connect.CodeInternal},
		"bad gateway":                  {status: http.StatusBadGateway, failures: 1, attempts: 2},
		"service unavailable":          {status: http.StatusServiceUnavailable, hint: "0", failures: 1, attempts: 2},
		"gateway timeout":              {status: http.StatusGatewayTimeout, failures: 1, attempts: 2},
		"exhausted rate limit budget":  {status: http.StatusTooManyRequests, hint: "0", failures: 11, attempts: 11, wantCode: connect.CodeResourceExhausted},
		"exhausted unavailable budget": {status: http.StatusServiceUnavailable, hint: "0", failures: 11, attempts: 11, wantCode: connect.CodeUnavailable},
		"retry opt out":                {status: http.StatusTooManyRequests, hint: "0", failures: 1, attempts: 1, wantCode: connect.CodeResourceExhausted, optOut: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			var originalBody []byte
			var bodyMutex sync.Mutex
			writer := connecthttp.NewErrorWriter()
			detail, err := connectproto.NewErrorDetail(&errdetails.ErrorInfo{Reason: "TEST_REASON"})
			if err != nil {
				t.Fatal(err)
			}
			apiError := connect.NewError(connect.CodeUnavailable, "temporarily unavailable")
			if tc.wantCode != 0 {
				apiError = connect.NewError(tc.wantCode, "request rejected").WithDetail(detail)
			}
			reply, err := proto.Marshal(&v1.CreateDeploymentResponse{Deployment: &v1.Deployment{Spec: &v1.DeploymentSpec{Id: "deployment-id"}}})
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt := int(attempts.Add(1))
				body, readErr := io.ReadAll(r.Body)
				if readErr != nil {
					t.Error(readErr)
					return
				}
				bodyMutex.Lock()
				if attempt == 1 {
					originalBody = body
				} else if !bytes.Equal(body, originalBody) {
					t.Error("retry changed deployment request body")
				}
				bodyMutex.Unlock()
				if r.Header.Get("Authorization") == "" {
					t.Error("retry lost authentication")
				}
				if attempt <= tc.failures {
					if tc.hint != "" {
						w.Header().Set(retryAfter, tc.hint)
					}
					if tc.wantCode != 0 {
						if err := writer.Write(w, r, apiError); err != nil {
							t.Error(err)
						}
					} else {
						w.WriteHeader(tc.status)
					}
					return
				}
				w.Header().Set("Content-Type", "application/proto")
				if _, err := w.Write(reply); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			source := accessTokenSourceFunc(func(context.Context) (string, error) { return retryTestToken, nil })
			client, err := coreweave.NewClient(server.URL, server.URL, time.Second, source, "test-user-agent")
			if err != nil {
				t.Fatal(err)
			}
			ctx, callInfo := connect.NewClientContext(t.Context())
			if tc.optOut {
				ctx = coreweave.WithoutRetries(ctx)
			}
			response, err := client.Inference.CreateDeployment(ctx, &v1.CreateDeploymentRequest{Name: "retry-test"})
			if got := int(attempts.Load()); got != tc.attempts {
				t.Fatalf("attempts=%d, want %d; error=%v", got, tc.attempts, err)
			}
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if response.GetDeployment().GetSpec().GetId() != "deployment-id" {
					t.Fatal("successful response lost")
				}
				return
			}
			var connectErr *connect.Error
			if !errors.As(err, &connectErr) || connectErr.Code() != tc.wantCode || connectErr.Message() != "request rejected" {
				t.Fatalf("API error changed: %v", err)
			}
			if callInfo.ResponseHeader().Get(retryAfter) != tc.hint {
				t.Fatalf("retry metadata lost: %v", callInfo.ResponseHeader())
			}
			if len(connectErr.Details()) != 1 {
				t.Fatalf("API error details lost: %v", err)
			}
			value, detailErr := connectproto.UnmarshalErrorDetail(connectErr.Details()[0])
			if detailErr != nil {
				t.Fatal(detailErr)
			}
			info, ok := value.(*errdetails.ErrorInfo)
			if !ok || info.GetReason() != "TEST_REASON" {
				t.Fatalf("error detail changed: %v", value)
			}
		})
	}
}

func TestClientCancelsRetryWait(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	waiting := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		waiting <- struct{}{}
	}))
	t.Cleanup(server.Close)
	client, err := coreweave.NewClient(server.URL, server.URL, time.Second, accessTokenSourceFunc(func(context.Context) (string, error) { return retryTestToken, nil }), "test-user-agent")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.Inference.CreateDeployment(ctx, &v1.CreateDeploymentRequest{}); done <- err }()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach server")
	}
	cancel()
	select {
	case err := <-done:
		var apiErr *connect.Error
		if !errors.Is(err, context.Canceled) && (!errors.As(err, &apiErr) || apiErr.Code() != connect.CodeCanceled) {
			t.Fatalf("cancellation lost: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not interrupt retry wait")
	}
	if attempts.Load() != 1 {
		t.Fatalf("canceled operation attempted %d requests", attempts.Load())
	}
}

func TestRawHTTPRetryExhaustionPreservesStatus(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	client, err := coreweave.NewClient(server.URL, server.URL, time.Second, accessTokenSourceFunc(func(context.Context) (string, error) { return retryTestToken, nil }), "test-user-agent")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetCallerIdentity(t.Context())
	if err == nil || !strings.Contains(err.Error(), "429 Too Many Requests") {
		t.Fatalf("final HTTP status lost: %v", err)
	}
	if attempts.Load() != 11 {
		t.Fatalf("attempts=%d, want 11", attempts.Load())
	}
}
