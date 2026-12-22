package schedule

import (
	"slices"
	"time"
)

type Spec struct {
	Every time.Duration
	At    string
	Days  []int
}

func Due(spec Spec, last, now time.Time) bool {
	if spec.Every > 0 {
		return last.IsZero() || now.Sub(last) >= spec.Every
	}
	at, err := time.ParseInLocation("15:04", spec.At, now.Location())
	if err != nil {
		return false
	}
	if len(spec.Days) > 0 && !slices.Contains(spec.Days, int(now.Weekday())) {
		return false
	}
	const catchUp = time.Hour
	target := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	return !now.Before(target) && now.Sub(target) <= catchUp && last.Before(target)
}
