package question

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	minOptions           = 2
	maxOptions           = 5
	maxQuestion          = 1000
	maxOptionLabel       = 60
	maxOptionDescription = 200
	maxThen              = 1000
)

func New(text string, options []store.Option, recommend int) (store.Question, error) {
	q := store.Question{Text: strings.TrimSpace(text), Recommended: recommend != 0}
	if err := checkLength("質問", q.Text, maxQuestion); err != nil {
		return q, err
	}
	if len(options) < minOptions || len(options) > maxOptions {
		return q, fmt.Errorf("選択肢は %d〜%d 個にしてください（%d 個ありました）", minOptions, maxOptions, len(options))
	}
	if recommend < 0 || recommend > len(options) {
		return q, fmt.Errorf("推奨は、選択肢の番号（1〜%d）で指定してください", len(options))
	}
	for _, o := range options {
		o.Label = strings.Join(strings.Fields(o.Label), " ")
		o.Description = strings.Join(strings.Fields(o.Description), " ")
		if err := errors.Join(checkLength("ラベル", o.Label, maxOptionLabel), checkLength("説明", o.Description, maxOptionDescription)); err != nil {
			return q, err
		}
		if slices.ContainsFunc(q.Options, func(p store.Option) bool { return p.Label == o.Label }) {
			return q, fmt.Errorf("ラベル「%s」が重なっています", o.Label)
		}
		q.Options = append(q.Options, o)
	}
	if q.Recommended {
		first := q.Options[recommend-1]
		q.Options = slices.Insert(slices.Delete(q.Options, recommend-1, recommend), 0, first)
	}
	return q, nil
}

func checkLength(name, s string, limit int) error {
	if n := len([]rune(s)); n == 0 || n > limit {
		return fmt.Errorf("%sは 1〜%d 字にしてください（%d 字ありました）", name, limit, n)
	}
	return nil
}

func CheckThen(then string) error {
	if err := checkLength("答えのあとにすること（--then）", then, maxThen); err != nil {
		return err
	}
	if strings.Contains(then, "```") || strings.ContainsFunc(then, func(r rune) bool { return Hidden(r) && r != '\ufe0e' && r != '\ufe0f' }) {
		return errors.New("答えのあとにすること（--then）に、``` と、見えない文字は書けません（渡す文をそのまま見せるため）")
	}
	return nil
}

func Hidden(r rune) bool {
	return r != '\n' && r != '\t' && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}
