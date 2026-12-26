package schedule

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Spec struct {
	Every    time.Duration
	AfterGap time.Duration
	Hour     int
	Minute   int
	Days     []time.Weekday
}

func (s Spec) Key() string {
	if s.Every > 0 {
		return "every=" + s.Every.String()
	}
	if s.AfterGap > 0 {
		return "after_gap=" + s.AfterGap.String()
	}
	text := fmt.Sprintf("at=%02d:%02d", s.Hour, s.Minute)
	if days := slices.Compact(slices.Sorted(slices.Values(s.Days))); len(days) > 0 && len(days) < 7 {
		parts := make([]string, len(days))
		for i, d := range days {
			parts[i] = strconv.Itoa(int(d))
		}
		text += ",days=" + strings.Join(parts, ".")
	}
	return text
}

func Due(spec Spec, last, now time.Time) bool {
	if spec.Every > 0 {
		return last.IsZero() || last.After(now) || now.Sub(last) >= spec.Every
	}
	if spec.AfterGap > 0 {
		return false
	}
	const catchUp = time.Hour
	for back := range 2 {
		weekday := (now.Weekday() + 7 - time.Weekday(back)) % 7
		if len(spec.Days) > 0 && !slices.Contains(spec.Days, weekday) {
			continue
		}
		target := time.Date(now.Year(), now.Month(), now.Day()-back, spec.Hour, spec.Minute, 0, 0, now.Location())
		limit := catchUp
		if target.Weekday() != weekday {
			limit += time.Hour
		}
		if !now.Before(target) && now.Sub(target) <= limit && last.Before(target) {
			return true
		}
	}
	return false
}
