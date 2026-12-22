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
		{"at late in the day", Spec{At: "09:00"}, at(21, 9, 0), at(22, 23, 0), true},
		{"at already ran", Spec{At: "09:00"}, at(22, 9, 0), at(22, 9, 30), false},
		{"weekday on Tuesday", Spec{At: "09:00", Days: weekdays}, time.Time{}, at(22, 9, 0), true},
		{"weekday on Sunday", Spec{At: "09:00", Days: weekdays}, time.Time{}, at(27, 9, 0), false},
	}
	for _, c := range cases {
		if got := Due(c.spec, c.last, c.now); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
