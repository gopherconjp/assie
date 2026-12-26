package schedule

import (
	"slices"
	"testing"
	"time"
)

func TestSpec_Key(t *testing.T) {
	t.Parallel()
	cases := []struct {
		spec Spec
		want string
	}{
		{Spec{Every: 4 * time.Hour}, "every=4h0m0s"},
		{Spec{AfterGap: 30 * time.Minute}, "after_gap=30m0s"},
		{Spec{}, "at=00:00"},
		{Spec{Hour: 9, Minute: 5}, "at=09:05"},
		{Spec{Hour: 21, Days: []time.Weekday{6}}, "at=21:00,days=6"},
		{Spec{Hour: 23, Minute: 59, Days: []time.Weekday{5, 1, 0, 1}}, "at=23:59,days=0.1.5"},
		{Spec{Hour: 9, Days: []time.Weekday{6, 5, 4, 3, 2, 1}}, "at=09:00,days=1.2.3.4.5.6"},
		{Spec{Hour: 9, Days: []time.Weekday{6, 5, 4, 3, 2, 1, 0}}, "at=09:00"},
	}
	for _, c := range cases {
		if got := c.spec.Key(); got != c.want {
			t.Errorf("got %q want %q", got, c.want)
		}
	}
}

func TestDue(t *testing.T) {
	t.Parallel()
	t.Run("times and gaps", func(t *testing.T) {
		t.Parallel()
		jst := time.FixedZone("JST", 9*3600)
		at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, jst) }
		weekdays := []time.Weekday{1, 2, 3, 4, 5}
		cases := []struct {
			name      string
			spec      Spec
			last, now time.Time
			want      bool
		}{
			{"every first run", Spec{Every: time.Hour}, time.Time{}, at(22, 9, 0), true},
			{"every too soon", Spec{Every: time.Hour}, at(22, 9, 0), at(22, 9, 59), false},
			{"every elapsed", Spec{Every: time.Hour}, at(22, 9, 0), at(22, 10, 0), true},
			{"every after the clock moved back", Spec{Every: time.Hour}, at(23, 9, 0), at(22, 9, 0), true},
			{"after a gap is not a time", Spec{AfterGap: time.Hour}, time.Time{}, at(22, 0, 0), false},
			{"at before time", Spec{Hour: 9}, time.Time{}, at(22, 8, 59), false},
			{"at on time", Spec{Hour: 9}, time.Time{}, at(22, 9, 0), true},
			{"at catch up", Spec{Hour: 9}, at(21, 9, 0), at(22, 9, 50), true},
			{"at too late", Spec{Hour: 9}, at(21, 9, 0), at(22, 10, 1), false},
			{"at exactly one hour late", Spec{Hour: 9}, at(21, 9, 0), at(22, 10, 0), true},
			{"at ran earlier the same day", Spec{Hour: 9}, at(22, 8, 59), at(22, 9, 0), true},
			{"at uses the minutes", Spec{Hour: 9, Minute: 30}, time.Time{}, at(22, 9, 29), false},
			{"at already ran", Spec{Hour: 9}, at(22, 9, 0), at(22, 9, 30), false},
			{"weekday on Tuesday", Spec{Hour: 9, Days: weekdays}, time.Time{}, at(22, 9, 0), true},
			{"weekday on Sunday", Spec{Hour: 9, Days: weekdays}, time.Time{}, at(27, 9, 0), false},
			{"Sunday is 0", Spec{Hour: 9, Days: []time.Weekday{0}}, time.Time{}, at(27, 9, 0), true},
			{"at catch up after midnight", Spec{Hour: 23, Minute: 30}, at(21, 23, 30), at(23, 0, 10), true},
			{"at already ran before midnight", Spec{Hour: 23, Minute: 30}, at(22, 23, 30), at(23, 0, 10), false},
			{"at too late after midnight", Spec{Hour: 23, Minute: 30}, at(21, 23, 30), at(23, 0, 31), false},
			{"at catch up on the first of the month", Spec{Hour: 23, Minute: 30}, time.Time{}, at(1, 0, 10), true},
			{"weekday of the time, not of now", Spec{Hour: 23, Minute: 30, Days: []time.Weekday{5}}, time.Time{}, at(26, 0, 10), true},
			{"weekday after midnight is not the day", Spec{Hour: 23, Minute: 30, Days: []time.Weekday{6}}, time.Time{}, at(26, 0, 10), false},
			{"Saturday caught up on Sunday", Spec{Hour: 23, Minute: 30, Days: []time.Weekday{6}}, time.Time{}, at(27, 0, 10), true},
		}
		for _, c := range cases {
			if got := Due(c.spec, c.last, c.now); got != c.want {
				t.Errorf("%s: got %v", c.name, got)
			}
		}
	})

	t.Run("day without midnight", func(t *testing.T) {
		t.Parallel()
		havana, err := time.LoadLocation("America/Havana")
		if err != nil {
			t.Fatal(err)
		}
		saturday := time.Date(2026, 3, 7, 0, 30, 0, 0, havana)
		sunday := time.Date(2026, 3, 8, 1, 0, 0, 0, havana)
		if !Due(Spec{Minute: 30, Days: []time.Weekday{0}}, saturday, sunday) {
			t.Error("Sunday routine did not run on the Sunday that starts at 01:00")
		}
		if Due(Spec{Minute: 30, Days: []time.Weekday{6}}, saturday, sunday) {
			t.Error("Saturday routine ran again on Sunday")
		}
		if !Due(Spec{}, saturday, sunday.Add(20*time.Second)) {
			t.Error("midnight routine did not run on the day that starts at 01:00")
		}
		if Due(Spec{}, saturday, sunday.Add(time.Hour+time.Second)) {
			t.Error("midnight routine ran more than an hour after the day started")
		}
	})
}

func FuzzDue(f *testing.F) {
	var zones []*time.Location
	for _, name := range []string{"Asia/Tokyo", "America/New_York", "Australia/Lord_Howe", "America/Santiago", "America/Havana", "Asia/Beirut"} {
		zone, err := time.LoadLocation(name)
		if err != nil {
			f.Fatal(err)
		}
		zones = append(zones, zone)
	}
	for zone := range zones {
		f.Add(uint8(zone), uint16(1134), uint16(0), uint16(9*60), uint8(0), uint8(0))
		f.Add(uint8(zone), uint16(1134), uint16(0), uint16(23*60+50), uint8(0), uint8(59))
		f.Add(uint8(zone), uint16(1214), uint16(0), uint16(2*60+30), uint8(0b0100001), uint8(59))
		f.Add(uint8(zone), uint16(296), uint16(0), uint16(0), uint8(0), uint8(0))
	}
	f.Fuzz(func(t *testing.T, zone uint8, date, minute, at uint16, days, step uint8) {
		loc, every := zones[int(zone)%len(zones)], time.Duration(step%60+1)*time.Minute
		spec := Spec{Hour: int(at) / 60 % 24, Minute: int(at) % 60}
		for d := range 7 {
			if days>>d&1 == 1 {
				spec.Days = append(spec.Days, time.Weekday(d))
			}
		}
		start := time.Unix(1_700_000_000, 0).Add(time.Duration(date%3472)*24*time.Hour + time.Duration(minute%1440)*time.Minute).In(loc)
		last, now, ran := start, start, 0
		for now.Sub(start) < 72*time.Hour {
			now = now.Add(every)
			if Due(spec, last, now) {
				last = now
				ran++
			}
		}
		want := 0
		for d := range 6 {
			day := time.Date(start.Year(), start.Month(), start.Day()+d-1, 12, 0, 0, 0, loc)
			target := time.Date(day.Year(), day.Month(), day.Day(), spec.Hour, spec.Minute, 0, 0, loc)
			if (len(spec.Days) == 0 || slices.Contains(spec.Days, day.Weekday())) && target.After(start) && !target.After(now) && now.Format(time.DateOnly) >= day.Format(time.DateOnly) {
				want++
			}
		}
		if ran != want {
			t.Errorf("%s from %s every %s: ran %d times, want %d", spec.Key(), start, every, ran, want)
		}
	})
}
