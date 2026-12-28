package coreweave

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"connectrpc.com/connect/v2"
	"github.com/coreweave/terraform-provider-coreweave/internal/auth"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRequestURL           = "https://example.test"
	testURLErrorGetOperation = "Get"
	testAPIEndpoint          = "https://api.example.test"
	testInvalidRetryAfter    = "invalid"
)

func TestBaseRetryPolicyRejectsWrappedPermanentRequestErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]error{
		"redirect exhaustion": &url.Error{Op: testURLErrorGetOperation, URL: testRequestURL, Err: errors.New("stopped after 10 redirects")},
		"invalid scheme":      &url.Error{Op: testURLErrorGetOperation, URL: "example.test", Err: errors.New("unsupported protocol scheme")},
		"invalid header":      &url.Error{Op: testURLErrorGetOperation, URL: testRequestURL, Err: errors.New("invalid header field value")},
		"certificate": &url.Error{
			Op:  testURLErrorGetOperation,
			URL: testRequestURL,
			Err: &tls.CertificateVerificationError{Err: errors.New("certificate is not trusted")},
		},
	}

	for name, requestErr := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			retry, err := baseRetryPolicy(nil, requestErr)
			assert.False(t, retry)
			require.ErrorIs(t, err, requestErr)
		})
	}
}

func TestRetryPolicyTransportErrors(t *testing.T) {
	t.Parallel()

	urlErr := func(err error) error {
		return &url.Error{Op: testURLErrorGetOperation, URL: testAPIEndpoint, Err: err}
	}

	tests := map[string]struct {
		err       error
		wantRetry bool
	}{
		"too many redirects":          {err: urlErr(errors.New("stopped after 10 redirects"))},
		"unsupported protocol scheme": {err: urlErr(errors.New(`unsupported protocol scheme "ftp"`))},
		"invalid header":              {err: urlErr(errors.New("net/http: invalid header field value"))},
		"untrusted certificate": {
			err: urlErr(&tls.CertificateVerificationError{Err: errors.New("certificate is not trusted")}),
		},
		"connection reset": {err: urlErr(errors.New("read: connection reset by peer")), wantRetry: true},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			retry, err := RetryPolicy(t.Context(), nil, test.err)
			assert.Equal(t, test.wantRetry, retry)
			if !test.wantRetry {
				require.Error(t, err, "non-retryable transport errors must be surfaced to the caller")
			}
		})
	}
}

func TestRetryPolicyResponses(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		status     int
		retryAfter string
		wantRetry  bool
	}{
		"rate limited":                {status: http.StatusTooManyRequests, retryAfter: "1", wantRetry: true},
		"rate limited with HTTP date": {status: http.StatusTooManyRequests, retryAfter: time.Now().Add(time.Minute).UTC().Format(http.TimeFormat), wantRetry: true},
		"quota exhausted":             {status: http.StatusTooManyRequests},
		"invalid rate limit hint":     {status: http.StatusTooManyRequests, retryAfter: testInvalidRetryAfter},
		"negative rate limit hint":    {status: http.StatusTooManyRequests, retryAfter: "-1"},
		"internal error":              {status: http.StatusInternalServerError},
		"bad gateway":                 {status: http.StatusBadGateway, wantRetry: true},
		"gateway timeout":             {status: http.StatusGatewayTimeout, wantRetry: true},
		"unexpected server error":     {status: 599},
		"invalid status":              {status: 0},
		"service unavailable":         {status: http.StatusServiceUnavailable, wantRetry: true},
		"not implemented":             {status: http.StatusNotImplemented},
		"unauthorized":                {status: http.StatusUnauthorized},
		"ok":                          {status: http.StatusOK},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			retry, _ := RetryPolicy(t.Context(), &http.Response{StatusCode: test.status, Header: http.Header{retryAfterHeader: []string{test.retryAfter}}}, nil)
			assert.Equal(t, test.wantRetry, retry)
		})
	}
}

func TestRetryPolicyContext(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, expire := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer expire()
	limited := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{retryAfterHeader: []string{"1"}}}
	for name, tc := range map[string]struct {
		ctx       context.Context
		response  *http.Response
		err       error
		wantRetry bool
		wantErr   error
	}{
		"canceled operation": {ctx: canceled, response: limited, wantErr: context.Canceled},
		"expired operation":  {ctx: expired, response: limited, wantErr: context.DeadlineExceeded},
		"canceled attempt":   {ctx: t.Context(), err: context.Canceled, wantErr: context.Canceled},
		"attempt timeout":    {ctx: t.Context(), err: context.DeadlineExceeded, wantRetry: true, wantErr: context.DeadlineExceeded},
		"opted out":          {ctx: WithoutRetries(t.Context()), response: limited},
		"missing response":   {ctx: t.Context()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			retry, err := RetryPolicy(tc.ctx, tc.response, tc.err)
			if retry != tc.wantRetry || !errors.Is(err, tc.wantErr) {
				t.Fatalf("RetryPolicy()=(%t,%v), want (%t,%v)", retry, err, tc.wantRetry, tc.wantErr)
			}
		})
	}
}

func TestRetryAfterDelay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		value string
		delay time.Duration
		valid bool
	}{
		"seconds":           {value: "30", delay: 30 * time.Second, valid: true},
		"zero":              {value: "0", valid: true},
		"date":              {value: now.Add(time.Minute).Format(http.TimeFormat), delay: time.Minute, valid: true},
		"past date":         {value: now.Add(-time.Minute).Format(http.TimeFormat), valid: true},
		"missing":           {},
		"negative":          {value: "-1"},
		"fractional":        {value: "0.5"},
		"invalid":           {value: "not a date"},
		"overflow duration": {value: "9223372037"},
		"overflow integer":  {value: "18446744073709551616"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			delay, valid := retryAfterDelay(tc.value, now)
			if delay != tc.delay || valid != tc.valid {
				t.Fatalf("retryAfterDelay()=(%s,%t), want (%s,%t)", delay, valid, tc.delay, tc.valid)
			}
		})
	}
}

func TestRetryBackoff(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"rate limit": http.StatusTooManyRequests, "unavailable": http.StatusServiceUnavailable} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := &http.Response{StatusCode: status, Header: http.Header{retryAfterHeader: []string{"30"}}}
			if delay := retryBackoff(200*time.Millisecond, 5*time.Second, 0, response); delay != 30*time.Second {
				t.Fatalf("server delay was shortened to %s", delay)
			}
		})
	}
	for name, tc := range map[string]struct {
		attempt int
		min     time.Duration
		max     time.Duration
	}{
		"first retry": {attempt: 0, min: 100 * time.Millisecond, max: 200 * time.Millisecond},
		"exponential": {attempt: 2, min: 400 * time.Millisecond, max: 800 * time.Millisecond},
		"capped":      {attempt: 10, min: 2500 * time.Millisecond, max: 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{retryAfterHeader: []string{"bad hint"}}}
			for range 100 {
				delay := retryBackoff(200*time.Millisecond, 5*time.Second, tc.attempt, response)
				if delay < tc.min || delay > tc.max {
					t.Fatalf("delay %s outside [%s,%s]", delay, tc.min, tc.max)
				}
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
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, server.URL, time.Second, auth.NewStaticTokenSource("test-token"), "test-user-agent")
	if err != nil {
		t.Fatal(err)
	}
	rc := client.httpClient.Transport.(*retryablehttp.RoundTripper).Client
	backoff := rc.Backoff
	rc.Backoff = func(minWait, maxWait time.Duration, attempt int, resp *http.Response) time.Duration {
		delay := backoff(minWait, maxWait, attempt, resp)
		waiting <- struct{}{}
		return delay
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.Inference.CreateDeployment(ctx, &v1.CreateDeploymentRequest{}); done <- err }()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not calculate retry backoff")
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

func TestRetryPolicyDeadlineBudget(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status    int
		hint      string
		wantRetry bool
	}{
		"429 matches deadline": {status: http.StatusTooManyRequests, hint: "10"},
		"429 exceeds deadline": {status: http.StatusTooManyRequests, hint: "60"},
		"503 matches deadline": {status: http.StatusServiceUnavailable, hint: "10"},
		"503 exceeds deadline": {status: http.StatusServiceUnavailable, hint: "60"},
		"429 fits deadline":    {status: http.StatusTooManyRequests, hint: "9", wantRetry: true},
		"503 fits deadline":    {status: http.StatusServiceUnavailable, hint: "9", wantRetry: true},
		"502 ignores hint":     {status: http.StatusBadGateway, hint: "60", wantRetry: true},
		"504 ignores hint":     {status: http.StatusGatewayTimeout, hint: "60", wantRetry: true},
		"503 invalid hint":     {status: http.StatusServiceUnavailable, hint: testInvalidRetryAfter, wantRetry: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				resp := &http.Response{StatusCode: tc.status, Header: http.Header{retryAfterHeader: []string{tc.hint}}}
				retry, err := RetryPolicy(ctx, resp, nil)
				if retry != tc.wantRetry || err != nil {
					t.Fatalf("RetryPolicy() = (%t, %v), want (%t, nil)", retry, err, tc.wantRetry)
				}
			})
		})
	}
}

type retryTrackedBody struct {
	io.ReadCloser
	closed bool
}

func (b *retryTrackedBody) Close() error {
	b.closed = true
	return b.ReadCloser.Close()
}

func TestRetryErrorHandler(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err        error
		noResponse bool
		noBody     bool
	}{
		"preserve exhausted API response": {},
		"close body on cancellation":      {err: context.Canceled},
		"close body on deadline":          {err: context.DeadlineExceeded},
		"error without response":          {err: context.Canceled, noResponse: true},
		"error without body":              {err: context.Canceled, noBody: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := &retryTrackedBody{ReadCloser: io.NopCloser(strings.NewReader("API error details"))}
			resp := &http.Response{StatusCode: http.StatusTooManyRequests, Body: body}
			if tc.noBody {
				resp.Body = nil
			}
			if tc.noResponse {
				resp = nil
			}
			got, err := retryErrorHandler(resp, tc.err, 11)
			if !errors.Is(err, tc.err) {
				t.Fatalf("error = %v, want %v", err, tc.err)
			}
			if tc.err != nil {
				if got != nil {
					t.Fatal("returned a response alongside an error")
				}
				if !tc.noResponse && !tc.noBody && !body.closed {
					t.Fatal("response body was not closed")
				}
				return
			}
			if got != resp || body.closed {
				t.Fatal("exhausted API response was discarded or closed")
			}
			data, readErr := io.ReadAll(got.Body)
			if readErr != nil || string(data) != "API error details" {
				t.Fatalf("body = %q, error = %v", data, readErr)
			}
			_ = got.Body.Close()
		})
	}
}

func TestClientClosesResponseOnPolicyError(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, server.URL, time.Second, auth.NewStaticTokenSource("test-token"), "test-user-agent")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rc := client.httpClient.Transport.(*retryablehttp.RoundTripper).Client
	policy := rc.CheckRetry
	var body *retryTrackedBody
	rc.CheckRetry = func(ctx context.Context, resp *http.Response, err error) (bool, error) {
		if resp != nil {
			body = &retryTrackedBody{ReadCloser: resp.Body}
			resp.Body = body
			// Reproduce cancellation after headers arrive but before policy evaluation.
			cancel()
		}
		return policy(ctx, resp, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.httpClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatal("returned a response alongside a policy error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if body == nil || !body.closed {
		t.Fatal("response body was not closed on the policy error path")
	}
}
