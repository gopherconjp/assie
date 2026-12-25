package a // want `^TestStale は .*known\.txt から消す` `^TestGone は .*known\.txt から消す`

import "testing"

func TestStale(t *testing.T) {}
