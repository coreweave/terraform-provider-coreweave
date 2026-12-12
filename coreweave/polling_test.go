package coreweave_test

import (
	"testing"
	"time"

	"github.com/coreweave/terraform-provider-coreweave/coreweave"
)

func TestPollingIntervalOr(t *testing.T) {
	t.Parallel()

	const production = 5 * time.Second

	if got := (coreweave.Polling{}).IntervalOr(production); got != production {
		t.Fatalf("zero Polling interval = %v, want production %v", got, production)
	}
	if got := (coreweave.Polling{Interval: time.Millisecond}).IntervalOr(production); got != time.Millisecond {
		t.Fatalf("overridden Polling interval = %v, want %v", got, time.Millisecond)
	}
}
