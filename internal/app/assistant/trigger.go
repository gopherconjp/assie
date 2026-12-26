package assistant

import (
	"sync"
	"time"
)

type reflectTrigger struct {
	retryAt time.Time

	mu    sync.Mutex
	force bool
}

func (t *reflectTrigger) request() {
	t.mu.Lock()
	t.force = true
	t.mu.Unlock()
}

func (t *reflectTrigger) takeRequest() bool {
	t.mu.Lock()
	force := t.force
	t.force = false
	t.mu.Unlock()
	if force {
		t.retryAt = time.Time{}
	}
	return force
}

func (t *reflectTrigger) waitUntil(at time.Time) {
	t.retryAt = at
}

func (t *reflectTrigger) due(now time.Time) bool {
	return !now.Before(t.retryAt)
}
