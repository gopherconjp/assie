package workload

import "testing"

func Test_load_RunWithin(t *testing.T) {
	t.Parallel()
	var l load
	left, ran := false, false
	l.RunWithin(func() {
		ran = true
		l.CloseWhenIdle(func() bool { left = true; return true })
		if left {
			t.Error("left while the work was running")
		}
	})
	if !ran || !left {
		t.Errorf("ran=%v left=%v", ran, left)
	}
	l.RunWithin(func() { t.Error("nothing may run after leaving") })
}

func Test_load_CloseWhenIdle(t *testing.T) {
	t.Parallel()
	var l load
	asked, leave := 0, false
	idle := func() bool { asked++; return leave }
	l.CloseWhenIdle(idle)
	if asked != 1 || !l.Enter() || !l.Enter() {
		t.Fatalf("asked=%d: must keep accepting until it may leave", asked)
	}
	l.Exit()
	if asked != 1 {
		t.Error("asked while busy")
	}
	l.CloseWhenIdle(nil)
	l.Exit()
	if asked != 1 || !l.Enter() {
		t.Error("must stay once told to")
	}
	leave = true
	l.CloseWhenIdle(idle)
	l.Exit()
	if asked != 2 || l.Enter() {
		t.Errorf("asked=%d: must close once it left", asked)
	}
	l.CloseWhenIdle(nil)
	l.CloseWhenIdle(idle)
	if asked != 2 {
		t.Error("must leave only once")
	}
}
