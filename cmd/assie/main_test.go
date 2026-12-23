package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gopherconjp/discord-agent/internal/config"
)

func TestMain(m *testing.M) {
	if url := os.Getenv(fakeDiscordEnv); url != "" {
		runAgainstFakeDiscord(url)
		return
	}
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	home, err := os.MkdirTemp("", "assie-home")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), config.StateDirEnv: filepath.Join(home, "state")} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}
