package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDiff = `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -3 +3,2 @@ func A() {
-old
+++ b/not-a-header
+new
@@ -9,2 +10,0 @@
-x
-y
@@ -20 +18 @@
-z
+w
`

func TestParseDiff(t *testing.T) {
	changed, err := parseDiff(strings.NewReader(sampleDiff))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(changed); got != "map[a.go:map[3:true 4:true 18:true]]" {
		t.Errorf("changed lines: %s", got)
	}
}

func TestRunReportsOnlyChangedLines(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	mutant := func(line int, status string) string {
		return fmt.Sprintf(`{"status":%q,"mutant":{"filePath":%q,"line":%d}}`, status, filepath.Join(root, "a.go"), line)
	}
	report := `{"results":[` + strings.Join([]string{
		mutant(3, "KILLED"),
		mutant(3, "SURVIVED"),
		mutant(4, "NOT_COVERED"),
		mutant(4, "NOT_VIABLE"),
		mutant(18, "TIMED_OUT"),
		mutant(5, "SURVIVED"),
	}, ",") + `]}`
	survivors := `[
		{"id":"far","status":"SURVIVED","file":"a.go","line":5,"before":"five","after":"5"},
		{"id":"near","status":"SURVIVED","file":"a.go","line":3,"function":"A","before":"a < b","after":"a <= b","missing":"a test where a == b."},
		{"id":"none","status":"NOT_COVERED","file":"a.go","line":4,"before":"c","after":"d"}
	]`
	for name, content := range map[string]string{"report.json": report, "survivors.json": survivors} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	if err := run(strings.NewReader(sampleDiff), &out, "report.json", "survivors.json", "https://example.com/blob/abc/"); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		marker + "\n",
		"| **合計** | 50.0% | 4 | 2 | 1 | 1 |\n",
		"**[L3](https://example.com/blob/abc/a.go#L3)** `A`",
		"-a < b\n+a <= b\n",
		"- `near` a test where a == b.\n",
		"- [L4](https://example.com/blob/abc/a.go#L4) を通るテストがない\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "far") {
		t.Errorf("unchanged line is reported:\n%s", got)
	}
}

func TestRunWithoutResults(t *testing.T) {
	t.Chdir(t.TempDir())
	var out strings.Builder
	if err := run(strings.NewReader(""), &out, "report.json", "survivors.json", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "試せる変異はありませんでした") {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestRenderStaysUnderCommentLimit(t *testing.T) {
	var list []survivor
	for i := range 2000 {
		list = append(list, survivor{ID: "id", Status: "SURVIVED", Line: i * 2, Before: strings.Repeat("あ", 500), After: "b"})
	}
	got := render(map[string]tally{"a.go": {survived: 2000}}, map[string][]survivor{"a.go": list}, "")
	if len(got) > 65536 {
		t.Errorf("comment is %d bytes", len(got))
	}
	if !strings.Contains(got, "か所を省きました") || !strings.Contains(got, "</details>") {
		t.Errorf("truncation is not reported")
	}
}

func TestRanges(t *testing.T) {
	if got := fmt.Sprint(ranges([]int{1, 1, 2, 4, 6, 7})); got != "[[1 2] [4 4] [6 7]]" {
		t.Errorf("ranges: %s", got)
	}
}
