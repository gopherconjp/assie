package chars

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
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

func Hidden(r rune) bool {
	return r != '\n' && r != '\t' && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

func HiddenInProse(r rune) bool {
	return Hidden(r) && r != '\ufe0e' && r != '\ufe0f'
}

func Reveal(s string, hidden func(rune) bool) string {
	var b strings.Builder
	for i := strings.IndexFunc(s, hidden); i >= 0; i = strings.IndexFunc(s, hidden) {
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteString(s[:i])
		for _, unit := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
		s = s[i+size:]
	}
	return b.String() + s
}
