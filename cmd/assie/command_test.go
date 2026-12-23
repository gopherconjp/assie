package main

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		args []string
		run  func([]string) error
		rest []string
	}{
		{nil, runLegacyDaemon, nil},
		{[]string{"-config", "x.yaml", "-debug"}, runLegacyDaemon, []string{"-config", "x.yaml", "-debug"}},
		{[]string{"daemon", "-debug"}, runDaemon, []string{"-debug"}},
		{[]string{"fetch", "-limit", "5", "1"}, runFetch, []string{"-limit", "5", "1"}},
		{[]string{"permission-mcp", "-socket", "s"}, runPermissionMCP, []string{"-socket", "s"}},
	} {
		got, rest, err := resolve(c.args)
		if err != nil {
			t.Fatal(err)
		}
		if reflect.ValueOf(got.run).Pointer() != reflect.ValueOf(c.run).Pointer() || !slices.Equal(rest, c.rest) {
			t.Errorf("%q: command=%q rest=%q", c.args, got.name, rest)
		}
	}
	if _, _, err := resolve([]string{"fetchh"}); err == nil {
		t.Error("unknown command must not start the daemon")
	}
}

func TestHelpListsCommands(t *testing.T) {
	var b bytes.Buffer
	if err := writeHelp(&b); err != nil {
		t.Fatal(err)
	}
	public, internal, ok := strings.Cut(b.String(), "内部用:")
	if !ok {
		t.Fatalf("no internal section: %s", b.String())
	}
	for _, c := range commands() {
		section := public
		if c.internal {
			section = internal
		}
		if !strings.Contains(section, "\n  "+c.name) {
			t.Errorf("%s is missing: %s", c.name, b.String())
		}
	}
}
