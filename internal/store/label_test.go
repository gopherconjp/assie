package store

import "testing"

func TestLabels(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{KindTask.Label(), "やること"},
		{KindDecide.Label(), "決めること"},
		{KindInfo.Label(), "お知らせ"},
		{Kind("x").Label(), ""},
		{StatusOpen.Label(), "あなたの番"},
		{StatusRunning.Label(), "進めています"},
		{StatusFailed.Label(), "失敗"},
		{StatusDone.Label(), "完了"},
		{StatusRejected.Label(), "しない"},
		{Status("x").Label(), "x"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
