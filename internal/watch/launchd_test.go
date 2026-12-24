package watch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type fakeLaunchd struct {
	loaded  bool
	unloads time.Duration
	leaves  time.Time
	calls   []string
}

func (f *fakeLaunchd) run(_ context.Context, args ...string) error {
	if len(f.calls) == 0 || f.calls[len(f.calls)-1] != args[0] {
		f.calls = append(f.calls, args[0])
	}
	gone := !f.loaded || !f.leaves.IsZero() && !time.Now().Before(f.leaves)
	switch args[0] {
	case "bootout":
		if gone {
			return &exec.ExitError{}
		}
		f.leaves = time.Now().Add(f.unloads)
	case "print":
		if gone {
			return &exec.ExitError{}
		}
	case "bootstrap":
		if !gone {
			return errors.New("still loaded")
		}
	}
	return nil
}

func TestRestartWaitsUntilTheJobIsGone(t *testing.T) {
	plist := filepath.Join(t.TempDir(), "x.plist")
	if err := os.WriteFile(plist, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		f     *fakeLaunchd
		calls []string
		fails string
	}{
		{"loaded", &fakeLaunchd{loaded: true, unloads: time.Minute}, []string{"bootout", "print", "bootstrap"}, ""},
		{"not loaded", &fakeLaunchd{}, []string{"bootout", "print", "bootstrap"}, ""},
		{"never ends", &fakeLaunchd{loaded: true, unloads: time.Hour}, []string{"bootout", "print"}, "止まりきりません"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				err := Launchd{Label: "l", Plist: plist, run: c.f.run}.Restart(t.Context())
				if !slices.Equal(c.f.calls, c.calls) {
					t.Errorf("calls=%q", c.f.calls)
				}
				if (err == nil) != (c.fails == "") || err != nil && !strings.Contains(err.Error(), c.fails) {
					t.Errorf("err=%v", err)
				}
			})
		})
	}
}

func TestRestartLeavesTheJobAloneWithoutItsPlist(t *testing.T) {
	f := &fakeLaunchd{loaded: true}
	if err := (Launchd{Label: "l", Plist: filepath.Join(t.TempDir(), "none"), run: f.run}).Restart(t.Context()); err == nil || len(f.calls) != 0 {
		t.Errorf("err=%v calls=%q", err, f.calls)
	}
}
