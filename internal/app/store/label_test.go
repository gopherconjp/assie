package store

import "testing"

func TestKind_Label(t *testing.T) {
	t.Parallel()
	for kind, want := range map[Kind]string{
		KindTask:   "やること",
		KindDecide: "決めること",
		KindInfo:   "お知らせ",
		"x":        "",
	} {
		if got := kind.Label(); got != want {
			t.Errorf("%s: got %q, want %q", kind, got, want)
		}
	}
}

func TestStatus_Label(t *testing.T) {
	t.Parallel()
	for status, want := range map[Status]string{
		StatusOpen:     "あなたの番",
		StatusRunning:  "進めています",
		StatusFailed:   "失敗",
		StatusDone:     "完了",
		StatusRejected: "しない",
		"x":            "x",
	} {
		if got := status.Label(); got != want {
			t.Errorf("%s: got %q, want %q", status, got, want)
		}
	}
}
