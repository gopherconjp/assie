package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCallsReachTheNamedTool(t *testing.T) {
	echo := Tool{Name: "echo", InputSchema: Object(map[string]any{}), Call: func(_ context.Context, arguments json.RawMessage) (string, error) { return string(arguments), nil }}
	fail := Tool{Name: "fail", InputSchema: Object(map[string]any{}), Call: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("だめ") }}
	in := strings.Join([]string{
		`{"id":1,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`,
		`{"id":2,"method":"tools/call","params":{"name":"fail"}}`,
		`{"id":3,"method":"tools/call","params":{"name":"other"}}`,
		`{"id":4,"method":"tools/call","params":[]}`,
	}, "\n")
	var out bytes.Buffer
	if err := Serve(t.Context(), strings.NewReader(in), &out, "s", echo, fail); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines=%q", lines)
	}
	for i, want := range []string{`{\"a\":1}`, "だめ", "知らない道具", "読めませんでした"} {
		if !strings.Contains(lines[i], want) || strings.Contains(lines[i], `"isError":true`) != (i > 0) {
			t.Errorf("%d: %s", i, lines[i])
		}
	}
}
