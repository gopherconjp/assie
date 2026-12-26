package assistant

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/handover"
)

func Test_process_requestDeploy(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{}, nil))
	if _, err := a.answer(t.Context(), query.Query{Name: query.Deploy}); err == nil {
		t.Error("without a supervisor the request must fail")
	}
	in, parent := io.Pipe()
	var out bytes.Buffer
	link, _ := handover.Connect(t.Context(), in, &out)
	a.RunUnder(link, "/copy/assie")
	if got := ask(t, a, query.Query{Name: query.Deploy}); got != deployAccepted || out.String() != "{\"type\":\"deploy\"}\n" {
		t.Errorf("answered %q, said %q", got, out.String())
	}
	if got := ask(t, a, query.Query{Name: query.Status}); strings.Contains(got, `"deploy"`) {
		t.Errorf("status=%s", got)
	}
	if _, err := io.WriteString(parent, `{"type":"deploy","deploy":{"state":"waiting","version":"v2","at":"2026-12-23T00:00:00.5Z"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); link.Deploy() == nil && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	var status struct{ Deploy handover.Status }
	if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Status})), &status); err != nil {
		t.Fatal(err)
	}
	if d := status.Deploy; d.State != handover.Waiting || d.Version != "v2" || d.At.Nanosecond() != 0 {
		t.Errorf("deploy=%+v", d)
	}
	_ = parent.Close()
	if _, err := a.runAgent(t.Context(), "p", ""); err != nil {
		t.Fatal(err)
	}
	req := reqs(a.llm.Runner.(*RunnerMock))[0]
	if !strings.Contains(req.MCPConfig, "/copy/assie") || strings.Contains(req.AppendSystem, "/copy/assie") {
		t.Errorf("the permission prompt runs from the copy, and the commands do not: %s", req.MCPConfig)
	}
}
