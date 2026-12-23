package agent

import (
	"testing"
	"time"
)

func TestTriggerWaitsUntilRetryAt(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var tr reflectTrigger
	if !tr.due(now) {
		t.Error("must be due before any failure")
	}
	tr.waitUntil(now)
	if tr.due(now.Add(-time.Nanosecond)) {
		t.Error("due before retryAt")
	}
	if !tr.due(now) {
		t.Error("must be due exactly at retryAt")
	}
}

func TestTriggerRequestClearsWaitOnce(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var tr reflectTrigger
	tr.waitUntil(now.Add(time.Minute))
	if tr.takeRequest() || tr.due(now) {
		t.Error("the wait must stay without a request")
	}
	tr.request()
	if !tr.takeRequest() || !tr.due(now) {
		t.Error("the request must clear the wait")
	}
	tr.waitUntil(now.Add(time.Minute))
	if tr.takeRequest() || tr.due(now) {
		t.Error("the request must be used once")
	}
}
