package health

import (
	"context"
	"errors"
	"fmt"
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
	broken  bool
	calls   []string
	args    []string
}

func (f *fakeLaunchd) run(_ context.Context, args ...string) error {
	if len(f.calls) == 0 || f.calls[len(f.calls)-1] != args[0] {
		f.calls = append(f.calls, args[0])
		f.args = append(f.args, strings.Join(args, " "))
	}
	if f.broken {
		return exec.ErrNotFound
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

func TestLaunchd_Restart(t *testing.T) {
	t.Parallel()
	t.Run("waits until the job is gone", func(t *testing.T) {
		t.Parallel()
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
			{"launchctl does not run", &fakeLaunchd{loaded: true, broken: true}, []string{"bootout", "print"}, "executable file not found"},
			{"never ends", &fakeLaunchd{loaded: true, unloads: time.Hour}, []string{"bootout", "print"}, "止まりきりません"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					err := Launchd{Label: "l", Plist: plist, run: c.f.run}.Restart(t.Context())
					if !slices.Equal(c.f.calls, c.calls) {
						t.Errorf("calls=%q", c.f.calls)
					}
					if c.f.broken && time.Since(start) != 0 {
						t.Errorf("kept asking for %s", time.Since(start))
					}
					if (err == nil) != (c.fails == "") || err != nil && !strings.Contains(err.Error(), c.fails) {
						t.Errorf("err=%v", err)
					}
				})
			})
		}
	})

	t.Run("leaves the job alone without its plist", func(t *testing.T) {
		t.Parallel()
		f := &fakeLaunchd{loaded: true}
		if err := (Launchd{Label: "l", Plist: filepath.Join(t.TempDir(), "none"), run: f.run}).Restart(t.Context()); err == nil || len(f.calls) != 0 {
			t.Errorf("err=%v calls=%q", err, f.calls)
		}
	})

	t.Run("names the job and its plist", func(t *testing.T) {
		t.Parallel()
		plist := filepath.Join(t.TempDir(), "x.plist")
		if err := os.WriteFile(plist, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		f := &fakeLaunchd{}
		if err := (Launchd{Label: "jp.example", Plist: plist, run: f.run}).Restart(t.Context()); err != nil {
			t.Fatal(err)
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if want := []string{"bootout " + domain + "/jp.example", "print " + domain + "/jp.example", "bootstrap " + domain + " " + plist}; !slices.Equal(f.args, want) {
			t.Errorf("args=%q want %q", f.args, want)
		}
	})
}

func Test_runCommand(t *testing.T) {
	t.Parallel()
	err := runCommand(t.Context(), "/bin/sh", "-c", "echo Bootstrap failed: 5 >&2; exit 5")
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 5 || !strings.Contains(err.Error(), "Bootstrap failed: 5") {
		t.Errorf("err=%v", err)
	}
	if err = runCommand(t.Context(), "/bin/sh", "-c", "true"); err != nil {
		t.Errorf("err=%v", err)
	}
	err = runCommand(t.Context(), filepath.Join(t.TempDir(), "none"), "print")
	if _, ok := errors.AsType[*exec.ExitError](err); err == nil || ok {
		t.Errorf("a command that cannot start must not look like a refusal: %v", err)
	}
}
