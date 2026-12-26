package assistant

import "sync"

type cards struct {
	syncing   sync.Mutex
	resending sync.Mutex
}
