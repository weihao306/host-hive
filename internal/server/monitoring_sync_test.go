package server

import (
	"testing"
	"time"

	"host-hive/internal/server/monitoring"
)

// TestSampleIntervalConstantMatchesSampler asserts the monitoring status constant
// never drifts from the real local sampling period: the page renders the interval
// from sample_interval_seconds, so both must stay 30 seconds together.
func TestSampleIntervalConstantMatchesSampler(t *testing.T) {
	if time.Duration(monitoring.SampleIntervalSeconds)*time.Second != sampleInterval {
		t.Fatalf("monitoring.SampleIntervalSeconds = %d, sampler uses %v",
			monitoring.SampleIntervalSeconds, sampleInterval)
	}
}
