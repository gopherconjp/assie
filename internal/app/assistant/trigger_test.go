package assistant

import (
	"testing"
	"time"
)

func Test_reflectTrigger_takeRequest(t *testing.T) {
	t.Parallel()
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
