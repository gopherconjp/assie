package health

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	launchctl    = "/bin/launchctl"
	unloadWait   = 90 * time.Second
	unloadEvery  = time.Second
	outputLimits = 300
)

type Launchd struct {
	Label string
	Plist string

	run func(ctx context.Context, args ...string) error
}

func runLaunchctl(ctx context.Context, args ...string) error {
	return runCommand(ctx, launchctl, args...)
}

func runCommand(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		text := []rune(strings.TrimSpace(string(out)))
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(name), args[0], err, string(text[:min(len(text), outputLimits)]))
	}
	return nil
}

func (l Launchd) Restart(ctx context.Context) error {
	if _, err := os.Stat(l.Plist); err != nil {
		return fmt.Errorf("plist を読めないので再起動しません: %w", err)
	}
	run := l.run
	if run == nil {
		run = runLaunchctl
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	target := domain + "/" + l.Label
	bootout := run(ctx, "bootout", target)
	if err := awaitUnload(ctx, run, target); err != nil {
		return errors.Join(bootout, err)
	}
	return run(ctx, "bootstrap", domain, l.Plist)
}

func awaitUnload(ctx context.Context, run func(context.Context, ...string) error, target string) error {
	ctx, cancel := context.WithTimeout(ctx, unloadWait)
	defer cancel()
	for {
		err := run(ctx, "print", target)
		if ctx.Err() != nil {
			return fmt.Errorf("%s が止まりきりません: %w", target, ctx.Err())
		}
		if _, refused := errors.AsType[*exec.ExitError](err); refused {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(unloadEvery):
		}
	}
}
