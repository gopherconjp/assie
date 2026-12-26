package clip

import (
	"strings"
	"unicode/utf8"
)

func Fit(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func CutAndMark(s string, n int, mark string) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + mark
}

func OneLine(s string) string {
	return CutAndMark(strings.Join(strings.Fields(s), " "), 200, "…")
}
