package auth_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coreweave/terraform-provider-coreweave/internal/auth"
	"github.com/stretchr/testify/require"
)

type timeoutRoundTripper func(*http.Request) (*http.Response, error)

func (f timeoutRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type deadlineBody struct{ ctx context.Context }

func (b deadlineBody) Read([]byte) (int, error) { <-b.ctx.Done(); return 0, b.ctx.Err() }
func (b deadlineBody) Close() error             { return nil }

func TestAPITimeoutCoversResponseBody(t *testing.T) {
	t.Parallel()
	base := timeoutRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: deadlineBody{req.Context()}}, nil
	})
	transport, err := auth.NewTransportWithTimeout(base, auth.NewStaticTokenSource("token"), "https://api.example.test", time.Millisecond)
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test", nil)
	require.NoError(t, err)
	response, err := transport.RoundTrip(request)
	require.NoError(t, err)
	defer response.Body.Close()
	_, err = io.ReadAll(response.Body)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAPITimeoutReleasedAfterResponse(t *testing.T) {
	const transportError = "error"
	for _, end := range []string{"close", "eof", transportError} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			var attemptContext context.Context
			expectedError := errors.New("request failed")
			base := timeoutRoundTripper(func(req *http.Request) (*http.Response, error) {
				attemptContext = req.Context()
				if end == transportError {
					return nil, expectedError
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("body"))}, nil
			})
			transport, err := auth.NewTransportWithTimeout(base, auth.NewStaticTokenSource("token"), "https://api.example.test", time.Hour)
			require.NoError(t, err)
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.test", nil)
			require.NoError(t, err)
			response, err := transport.RoundTrip(request)
			if end == transportError {
				require.ErrorIs(t, err, expectedError)
			} else {
				require.NoError(t, err)
				if end == "eof" {
					_, err = io.ReadAll(response.Body)
					require.NoError(t, err)
					require.ErrorIs(t, attemptContext.Err(), context.Canceled)
				}
				require.NoError(t, response.Body.Close())
			}
			require.ErrorIs(t, attemptContext.Err(), context.Canceled)
		})
	}
}
