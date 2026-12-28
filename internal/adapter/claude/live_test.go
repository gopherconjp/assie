package claude

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestLive_Push(t *testing.T) {
	t.Parallel()
	l := NewLive(time.Minute)
	if !l.Push("6", "a") || !l.Push("7", "b") {
		t.Fatal("must accept messages while open")
	}
	for _, want := range []string{"a", "b"} {
		if h, ok := l.Next(); !ok || h.Text != want || h.Key == "" {
			t.Errorf("h=%+v ok=%v want=%s", h, ok, want)
		}
	}
	l.Close()
	if l.Push("8", "c") {
		t.Error("must refuse messages after closing")
	}
	if h, ok := l.Next(); ok {
		t.Errorf("handed over a refused message: %+v", h)
	}
}

func TestLive_Pushed(t *testing.T) {
	t.Parallel()
	l := NewLive(time.Minute)
	l.Push("6", "a")
	h, _ := l.Next()
	l.Take(h.Key)
	l.Close()
	l.Push("7", "b")
	if !l.Pushed("6") || l.Pushed("7") {
		t.Errorf("6=%v 7=%v", l.Pushed("6"), l.Pushed("7"))
	}
}

func TestLive_Next(t *testing.T) {
	t.Parallel()
	t.Run("hands over what was left before closing", func(t *testing.T) {
		t.Parallel()
		l := NewLive(time.Minute)
		l.Push("6", "a")
		l.Close()
		if h, ok := l.Next(); !ok || h.Text != "a" {
			t.Errorf("h=%+v ok=%v", h, ok)
		}
		if h, ok := l.Next(); ok {
			t.Errorf("h=%+v", h)
		}
	})

	t.Run("waits", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			act  func(*Live)
			want string
			ok   bool
		}{
			{"for a message", func(l *Live) { l.Push("6", "a") }, "a", true},
			{"for closing", (*Live).Close, "", false},
			{"for the last answer", func(l *Live) { l.CloseIfAllTaken() }, "", false},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					l := NewLive(time.Minute)
					var h Handover
					var ok, done bool
					go func() {
						h, ok = l.Next()
						done = true
					}()
					synctest.Wait()
					if done {
						t.Error("must wait")
					}
					c.act(l)
					synctest.Wait()
					if !done || h.Text != c.want || ok != c.ok {
						t.Errorf("done=%v h=%+v ok=%v", done, h, ok)
					}
					l.Close()
				})
			})
		}
	})
}

func TestLive_Take(t *testing.T) {
	t.Parallel()
	l := NewLive(time.Minute)
	l.Push("6", "a")
	h, _ := l.Next()
	for _, c := range []struct {
		key, id string
		ok      bool
	}{{"unknown", "", false}, {h.Key, "6", true}, {h.Key, "", false}} {
		if id, ok := l.Take(c.key); id != c.id || ok != c.ok {
			t.Errorf("%s: id=%q ok=%v", c.key, id, ok)
		}
	}
}

func TestLive_CloseIfAllTaken(t *testing.T) {
	t.Parallel()
	l := NewLive(time.Minute)
	l.Push("6", "a")
	h, _ := l.Next()
	if !l.CloseIfAllTaken() || !l.Push("7", "b") {
		t.Error("must stay open while a message is not taken")
	}
	l.Take(h.Key)
	h, _ = l.Next()
	l.Take(h.Key)
	if l.CloseIfAllTaken() || l.Push("8", "c") {
		t.Error("must close once every message is taken")
	}
}
