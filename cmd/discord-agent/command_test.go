package main

import (
	"slices"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		args []string
		name string
		rest []string
	}{
		{[]string{"daemon", "-debug"}, "daemon", []string{"-debug"}},
		{[]string{"fetch", "-limit", "5", "1"}, "fetch", []string{"-limit", "5", "1"}},
		{[]string{"permission-mcp", "-socket", "s"}, "permission-mcp", []string{"-socket", "s"}},
		{[]string{"--help"}, "help", nil},
	} {
		got, rest, err := resolve(c.args)
		if err != nil {
			t.Fatal(err)
		}
		if got.name != c.name || !slices.Equal(rest, c.rest) {
			t.Errorf("%q: command=%q rest=%q", c.args, got.name, rest)
		}
	}
	for _, args := range [][]string{{"fetchh"}, {"-config", "x.yaml"}} {
		if _, _, err := resolve(args); err == nil {
			t.Errorf("%q must be an error", args)
		}
	}
}

func TestHelpListsCommands(t *testing.T) {
	help := helpText()
	if _, _, err := resolve(nil); err == nil || err.Error() != help {
		t.Errorf("no arguments must fail with the help: %v", err)
	}
	public, internal, ok := strings.Cut(help, "内部用:")
	if !ok {
		t.Fatalf("no internal section: %s", help)
	}
	for _, c := range commands() {
		section := public
		if c.internal {
			section = internal
		}
		if !strings.Contains(section, "\n  "+c.name) {
			t.Errorf("%s is missing: %s", c.name, help)
		}
	}
}
