package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var echo = Tool{Name: "echo", InputSchema: Object(map[string]any{}), Call: func(_ context.Context, arguments json.RawMessage) (string, error) { return string(arguments), nil }}

func TestServe(t *testing.T) {
	t.Parallel()
	fail := Tool{Name: "fail", InputSchema: Object(map[string]any{}), Call: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("だめ") }}
	in := strings.Join([]string{`{"id":1,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`, `{"id":2,"method":"tools/call","params":{"name":"fail"}}`, `{"id":3,"method":"tools/call","params":{"name":"other"}}`, `{"id":4,"method":"tools/call","params":[]}`}, "\n")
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

func FuzzServe(f *testing.F) {
	for _, in := range []string{"", "broken\n[]\nnull", `{"method":"ping"}`, `{"id":null,"method":1}`, `{"id":{"a": 1},"method":"initialize","params":[]}`, `{"id":2,"method":"tools/list"}`, `{"id":3,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`} {
		f.Add([]byte(in))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		var out bytes.Buffer
		if err := Serve(t.Context(), strings.NewReader(string(in)+"\n"+`{"id":"last","method":"ping"}`), &out, "s", echo); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if len(lines) > bytes.Count(in, []byte("\n"))+2 || lines[len(lines)-1] != `{"jsonrpc":"2.0","id":"last","result":{}}` {
			t.Errorf("lines=%q", lines)
		}
		for _, line := range lines {
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("%v: %q", err, line)
			}
			if len(m) != 3 || m["id"] == nil || (m["result"] == nil) == (m["error"] == nil) {
				t.Errorf("response=%q", line)
			}
		}
	})
}
