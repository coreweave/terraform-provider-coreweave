package coreweave

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/coreweave/terraform-provider-coreweave/internal/auth"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
)

var (
	// A regular expression to match the error returned by net/http when the
	// configured number of redirects is exhausted. This error isn't typed
	// specifically so we resort to matching on the error string.
	redirectsErrorRe = regexp.MustCompile(`stopped after \d+ redirects\z`)

	// A regular expression to match the error returned by net/http when the
	// scheme specified in the URL is invalid. This error isn't typed
	// specifically so we resort to matching on the error string.
	schemeErrorRe = regexp.MustCompile(`unsupported protocol scheme`)

	// A regular expression to match the error returned by net/http when a
	// request header or value is invalid. This error isn't typed
	// specifically so we resort to matching on the error string.
	invalidHeaderErrorRe = regexp.MustCompile(`invalid header`)

	// A regular expression to match the error returned by net/http when the
	// TLS certificate is not trusted. This error isn't typed
	// specifically so we resort to matching on the error string.
	notTrustedErrorRe = regexp.MustCompile(`certificate is not trusted`)
)

func baseRetryPolicy(resp *http.Response, err error) (bool, error) {
	if err != nil {
		if permanentErr := permanentRequestError(err); permanentErr != nil {
			return false, permanentErr
		}

		// The error is likely recoverable so retry.
		return true, nil
	}

	if resp == nil {
		return false, nil
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		// Quota exhaustion uses the same status as rate limiting. Retry-After is the
		// server's signal that waiting can help; permanent quota failures omit it.
		_, retryable := retryAfterDelay(resp.Header.Get(retryAfterHeader), time.Now())
		return retryable, nil
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true, nil
	}

	return false, nil
}

// permanentRequestError returns the request error when retrying cannot change
// the outcome, such as malformed requests, exhausted redirects, or certificate
// verification failures.
func permanentRequestError(err error) error {
	var certificateErr *tls.CertificateVerificationError
	if errors.As(err, &certificateErr) {
		return err
	}

	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return nil
	}

	if redirectsErrorRe.MatchString(urlErr.Error()) ||
		schemeErrorRe.MatchString(urlErr.Error()) ||
		invalidHeaderErrorRe.MatchString(urlErr.Error()) ||
		notTrustedErrorRe.MatchString(urlErr.Error()) {
		return urlErr
	}

	return nil
}

// IsPermanentRequestError reports whether retrying a malformed request,
// exhausted redirect, or certificate-verification failure cannot change the
// outcome.
func IsPermanentRequestError(err error) bool {
	return permanentRequestError(err) != nil
}

type withoutRetriesKey struct{}

// WithoutRetries disables HTTP retries for a non-idempotent operation whose
// outcome cannot be recovered after a lost response.
func WithoutRetries(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutRetriesKey{}, true)
}

func RetryPolicy(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if disabled, _ := ctx.Value(withoutRetriesKey{}).(bool); disabled {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return false, err
	}

	// Retry an attempt-level timeout with a freshly resolved token.
	if errors.Is(err, context.DeadlineExceeded) {
		return true, err
	}

	// Token sources own their retry policy; do not retry their other failures.
	if auth.IsTokenSourceError(err) {
		return false, err
	}

	// Stop before retryablehttp drains the response if the server's delay cannot fit.
	// Returning the response lets callers retain the API status and structured details.
	if err == nil && resp != nil && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) {
		if deadline, ok := ctx.Deadline(); ok {
			now := time.Now()
			if delay, valid := retryAfterDelay(resp.Header.Get(retryAfterHeader), now); valid && delay >= deadline.Sub(now) {
				return false, nil
			}
		}
	}

	return baseRetryPolicy(resp, err)
}

const retryAfterHeader = "Retry-After"

// retryAfterDelay accepts both HTTP forms without allowing delta-seconds to overflow a duration.
func retryAfterDelay(value string, now time.Time) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		const maxSeconds = uint64((1<<63 - 1) / time.Second)
		if seconds > maxSeconds {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	return max(when.Sub(now), 0), true
}

// retryBackoff keeps the server's requested delay, including values above the local cap.
// Equal jitter on the exponential fallback spreads Terraform's parallel requests across the retry window.
func retryBackoff(minWait, maxWait time.Duration, attempt int, resp *http.Response) time.Duration {
	if resp != nil && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) {
		if delay, ok := retryAfterDelay(resp.Header.Get(retryAfterHeader), time.Now()); ok {
			return delay
		}
	}
	delay := retryablehttp.DefaultBackoff(minWait, maxWait, attempt, nil)
	if delay <= 0 {
		return 0
	}
	//nolint:gosec // Retry jitter does not require cryptographic randomness.
	return delay - time.Duration(rand.Int64N(int64(delay/2)+1))
}

// retryErrorHandler preserves exhausted API responses but closes bodies that an
// http.Client would otherwise discard when the transport also returns an error.
func retryErrorHandler(resp *http.Response, err error, _ int) (*http.Response, error) {
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	return resp, nil
}
