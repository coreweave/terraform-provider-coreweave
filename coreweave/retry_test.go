package coreweave

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRequestURL           = "https://example.test"
	testURLErrorGetOperation = "Get"
	testAPIEndpoint          = "https://api.example.test"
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
		"invalid rate limit hint":     {status: http.StatusTooManyRequests, retryAfter: "invalid"},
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
