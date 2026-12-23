package schedule

import (
	"testing"
	"time"
)

func TestDue(t *testing.T) {
	jst := time.FixedZone("JST", 9*3600)
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, jst) }
	weekdays := []int{1, 2, 3, 4, 5}
	cases := []struct {
		name      string
		spec      Spec
		last, now time.Time
		want      bool
	}{
		{"every first run", Spec{Every: time.Hour}, time.Time{}, at(22, 9, 0), true},
		{"every too soon", Spec{Every: time.Hour}, at(22, 9, 0), at(22, 9, 59), false},
		{"every elapsed", Spec{Every: time.Hour}, at(22, 9, 0), at(22, 10, 0), true},
		{"at before time", Spec{At: "09:00"}, time.Time{}, at(22, 8, 59), false},
		{"at on time", Spec{At: "09:00"}, time.Time{}, at(22, 9, 0), true},
		{"at catch up", Spec{At: "09:00"}, at(21, 9, 0), at(22, 9, 50), true},
		{"at too late", Spec{At: "09:00"}, at(21, 9, 0), at(22, 10, 1), false},
		{"at exactly one hour late", Spec{At: "09:00"}, at(21, 9, 0), at(22, 10, 0), true},
		{"at ran earlier the same day", Spec{At: "09:00"}, at(22, 8, 59), at(22, 9, 0), true},
		{"at uses the minutes", Spec{At: "09:30"}, time.Time{}, at(22, 9, 29), false},
		{"at is not a time", Spec{At: "later"}, time.Time{}, at(22, 0, 0), false},
		{"at already ran", Spec{At: "09:00"}, at(22, 9, 0), at(22, 9, 30), false},
		{"weekday on Tuesday", Spec{At: "09:00", Days: weekdays}, time.Time{}, at(22, 9, 0), true},
		{"weekday on Sunday", Spec{At: "09:00", Days: weekdays}, time.Time{}, at(27, 9, 0), false},
		{"Sunday is 0", Spec{At: "09:00", Days: []int{0}}, time.Time{}, at(27, 9, 0), true},
	}
	for _, c := range cases {
		if got := Due(c.spec, c.last, c.now); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
