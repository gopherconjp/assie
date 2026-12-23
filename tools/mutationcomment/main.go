package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	marker       = "<!-- gomu -->"
	maxBytes     = 55000
	maxCodeLines = 6
	maxCodeRunes = 160
)

type mutationReport struct {
	Results []struct {
		Status string `json:"status"`
		Mutant struct {
			FilePath string `json:"filePath"`
			Line     int    `json:"line"`
		} `json:"mutant"`
	} `json:"results"`
}

type survivor struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Function string `json:"function"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Missing  string `json:"missing"`
	Removed  bool   `json:"removed"`
	Stale    bool   `json:"stale"`
}

type changedLines map[string]map[int]bool

type tally struct {
	detected, survived, notCovered, failed int
}

func main() {
	reportPath := flag.String("report", "mutation-report.json", "JSON report of gomu run")
	survivorsPath := flag.String("survivors", "", "output of gomu survivors --format json")
	blob := flag.String("blob", "", "URL prefix that file links start with")
	flag.Parse()
	if err := run(os.Stdin, os.Stdout, *reportPath, *survivorsPath, *blob); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(diff io.Reader, out io.Writer, reportPath, survivorsPath, blob string) error {
	changed, err := parseDiff(diff)
	if err != nil {
		return err
	}
	var report mutationReport
	if err := readJSON(reportPath, &report); err != nil {
		return err
	}
	var survivors []survivor
	if err := readJSON(survivorsPath, &survivors); err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	tallies, err := count(report, changed, root)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, render(tallies, pick(survivors, changed), blob))
	return err
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func parseDiff(r io.Reader) (changedLines, error) {
	changed := changedLines{}
	file := ""
	left := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if left > 0 && (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")) {
			left--
			continue
		}
		if name, ok := strings.CutPrefix(line, "+++ b/"); ok {
			file = name
			continue
		}
		if !strings.HasPrefix(line, "@@ ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("unexpected hunk header: %s", line)
		}
		_, removed, err := hunkRange(fields[1])
		if err != nil {
			return nil, err
		}
		start, added, err := hunkRange(fields[2])
		if err != nil {
			return nil, err
		}
		left = removed + added
		if added > 0 && changed[file] == nil {
			changed[file] = map[int]bool{}
		}
		for i := range added {
			changed[file][start+i] = true
		}
	}
	return changed, sc.Err()
}

func hunkRange(s string) (start, length int, err error) {
	first, rest, found := strings.Cut(s[1:], ",")
	if start, err = strconv.Atoi(first); err != nil {
		return 0, 0, err
	}
	if !found {
		return start, 1, nil
	}
	length, err = strconv.Atoi(rest)
	return start, length, err
}

func count(report mutationReport, changed changedLines, root string) (map[string]tally, error) {
	tallies := map[string]tally{}
	for _, r := range report.Results {
		file := r.Mutant.FilePath
		if filepath.IsAbs(file) {
			rel, err := filepath.Rel(root, file)
			if err != nil {
				return nil, err
			}
			file = rel
		}
		file = filepath.ToSlash(file)
		if !changed[file][r.Mutant.Line] {
			continue
		}
		t := tallies[file]
		switch r.Status {
		case "KILLED", "TIMED_OUT":
			t.detected++
		case "SURVIVED":
			t.survived++
		case "NOT_COVERED":
			t.notCovered++
		case "ERROR":
			t.failed++
		default:
			continue
		}
		tallies[file] = t
	}
	return tallies, nil
}

func pick(survivors []survivor, changed changedLines) map[string][]survivor {
	picked := map[string][]survivor{}
	for _, s := range survivors {
		if !s.Stale && changed[s.File][s.Line] {
			picked[s.File] = append(picked[s.File], s)
		}
	}
	for _, list := range picked {
		slices.SortStableFunc(list, func(a, b survivor) int { return cmp.Compare(a.Line, b.Line) })
	}
	return picked
}

func (t tally) total() int { return t.detected + t.survived + t.notCovered }

func (t tally) row(name string) string {
	score := "-"
	if t.total() > 0 {
		score = fmt.Sprintf("%.1f%%", 100*float64(t.detected)/float64(t.total()))
	}
	return fmt.Sprintf("| %s | %s | %d | %d | %d | %d |\n", name, score, t.total(), t.detected, t.survived, t.notCovered)
}

func render(tallies map[string]tally, survivors map[string][]survivor, blob string) string {
	var b strings.Builder
	b.WriteString(marker + "\n## Mutation testing（gomu）\n\n")
	files := make([]string, 0, len(tallies))
	var sum tally
	for file, t := range tallies {
		files = append(files, file)
		sum.detected += t.detected
		sum.survived += t.survived
		sum.notCovered += t.notCovered
		sum.failed += t.failed
	}
	slices.Sort(files)
	if len(files) == 0 {
		b.WriteString("この PR で変わった行に、試せる変異はありませんでした。\n")
		return b.String()
	}
	b.WriteString("この PR で変わった行をわざと書き換え（変異）、テストが落ちるかを確かめた結果です。\n\n")
	b.WriteString("| ファイル | スコア | 変異 | 検出 | 見逃し | テストが通らない |\n| --- | ---: | ---: | ---: | ---: | ---: |\n")
	b.WriteString(sum.row("**合計**"))
	for _, file := range files {
		b.WriteString(tallies[file].row("`" + file + "`"))
	}
	if sum.failed > 0 {
		fmt.Fprintf(&b, "\n⚠️ 実行に失敗した変異が %d 件あります（スコアには含めていません）。workflow のログを見てください。\n", sum.failed)
	}
	if sum.survived+sum.notCovered == 0 {
		b.WriteString("\n✅ 見逃しはありません。\n")
		return b.String()
	}
	b.WriteString("\n### 直すところ\n\n`-` を `+` に変えてもテストが通ります。変えたら落ちるテストを足してください。\n\n")
	omitted := 0
	for _, file := range files {
		list := survivors[file]
		if len(list) == 0 {
			continue
		}
		entries := fileEntries(list, blob+file)
		if b.Len()+len(entries[0]) > maxBytes {
			omitted += len(entries)
			continue
		}
		fmt.Fprintf(&b, "<details>\n<summary><code>%s</code>（見逃し %d・テストが通らない %d）</summary>\n\n", file, tallies[file].survived, tallies[file].notCovered)
		for i, e := range entries {
			if b.Len()+len(e) > maxBytes {
				omitted += len(entries) - i
				break
			}
			b.WriteString(e)
		}
		b.WriteString("</details>\n\n")
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "長いので %d か所を省きました。\n\n", omitted)
	}
	b.WriteString("手元では `mise run mutation` で同じ結果を出し、`gomu run --only <ID>` で 1 件ずつ確かめられます。\n")
	return b.String()
}

func fileEntries(list []survivor, url string) []string {
	var entries []string
	var uncovered []int
	var lines [][]survivor
	for _, s := range list {
		if s.Status == "NOT_COVERED" {
			uncovered = append(uncovered, s.Line)
			continue
		}
		if n := len(lines); n > 0 && lines[n-1][0].Line == s.Line {
			lines[n-1] = append(lines[n-1], s)
			continue
		}
		lines = append(lines, []survivor{s})
	}
	for _, r := range ranges(uncovered) {
		anchor := fmt.Sprintf("L%d", r[0])
		if r[1] > r[0] {
			anchor += fmt.Sprintf("-L%d", r[1])
		}
		entries = append(entries, fmt.Sprintf("- [%s](%s#%s) を通るテストがない\n", anchor, url, anchor))
	}
	for _, group := range lines {
		entries = append(entries, lineEntry(group, url))
	}
	return entries
}

func ranges(lines []int) [][2]int {
	var out [][2]int
	for _, l := range lines {
		if n := len(out); n > 0 && l <= out[n-1][1]+1 {
			out[n-1][1] = l
			continue
		}
		out = append(out, [2]int{l, l})
	}
	return out
}

func lineEntry(group []survivor, url string) string {
	var b strings.Builder
	first := group[0]
	fmt.Fprintf(&b, "\n**[L%d](%s#L%d)**", first.Line, url, first.Line)
	if first.Function != "" {
		fmt.Fprintf(&b, " `%s`", first.Function)
	}
	b.WriteString("\n\n````diff\n")
	for i, s := range group {
		if i == 0 || s.Before != group[i-1].Before {
			b.WriteString(code("-", s.Before))
		}
		if s.Removed {
			b.WriteString("+ （行を消す）\n")
			continue
		}
		b.WriteString(code("+", s.After))
	}
	b.WriteString("````\n\n")
	for _, s := range group {
		fmt.Fprintf(&b, "- `%s` %s\n", s.ID, s.Missing)
	}
	return b.String()
}

func code(sign, text string) string {
	lines := strings.Split(text, "\n")
	cut := len(lines) > maxCodeLines
	if cut {
		lines = lines[:maxCodeLines]
	}
	var b strings.Builder
	for _, l := range lines {
		if r := []rune(l); len(r) > maxCodeRunes {
			l = string(r[:maxCodeRunes]) + "…"
		}
		b.WriteString(sign + l + "\n")
	}
	if cut {
		b.WriteString(sign + "…\n")
	}
	return b.String()
}
