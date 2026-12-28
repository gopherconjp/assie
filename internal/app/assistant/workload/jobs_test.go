package workload

import (
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

func Test_jobs_take(t *testing.T) {
	t.Parallel()
	channel := func(id string) Lane { return Lane{Place: talk.Channel(id)} }
	ownerDM, guest, otherGuest := Lane{Place: talk.OwnerDM}, Lane{Place: talk.Guest("c", "98")}, Lane{Place: talk.Guest("c", "99")}
	for _, c := range []struct {
		name    string
		waiting []Lane
		want    []Lane
	}{
		{"one at a time in a place", []Lane{channel("a"), channel("a"), channel("b")}, []Lane{channel("a"), channel("b")}},
		{"up to the limit", []Lane{channel("a"), {Item: 1}, {Item: 2}}, []Lane{channel("a"), {Item: 1}}},
		{"owners DM is not held back by the limit", []Lane{channel("a"), channel("b"), channel("c"), ownerDM}, []Lane{channel("a"), channel("b"), ownerDM}},
		{"guests run one at a time", []Lane{guest, otherGuest, channel("a"), channel("b")}, []Lane{guest, channel("a"), channel("b")}},
		{"routines run one at a time", []Lane{{Routine: "b"}, channel("a")}, []Lane{channel("a")}},
		{"people in one channel are apart", []Lane{channel("a"), {Place: talk.Member("a", "21")}}, []Lane{channel("a"), {Place: talk.Member("a", "21")}}},
	} {
		j := newJobs(2)
		j.Begin(Lane{Routine: "a"})
		for _, l := range c.waiting {
			j.add(job{lane: l})
		}
		var got []Lane
		for next, ok := j.take(); ok; next, ok = j.take() {
			got = append(got, next.lane)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func Test_jobs_GiveRoomWhileAsking(t *testing.T) {
	t.Parallel()
	j := newJobs(1)
	first, second := Lane{Item: 1}, Lane{Item: 2}
	takes := func(want Lane) {
		t.Helper()
		if got, _ := j.take(); got.lane != want {
			t.Errorf("took %+v, want %+v", got.lane, want)
		}
	}
	for _, l := range []Lane{first, second, second, first} {
		j.add(job{lane: l})
	}
	takes(first)
	takes(Lane{})
	answered, also := j.GiveRoomWhileAsking(first, true), j.GiveRoomWhileAsking(first, true)
	takes(second)
	answered()
	j.Finish(second)
	takes(second)
	also()
	third := Lane{Item: 3}
	j.add(job{lane: third})
	takes(Lane{})
	j.Finish(second)
	takes(Lane{})
	asking := j.GiveRoomWhileAsking(first, true)
	takes(third)
	j.Finish(third)
	asking()
	late := j.GiveRoomWhileAsking(first, true)
	j.Finish(first)
	takes(first)
	late()
	j.add(job{lane: second})
	takes(Lane{})
	j.GiveRoomWhileAsking(Lane{Item: 9}, true)()
	j.Finish(first)
	guest := Lane{Place: talk.Guest("c", "99")}
	j.Begin(guest)
	defer j.GiveRoomWhileAsking(guest, true)()
	takes(second)
}

func Test_jobs_add(t *testing.T) {
	t.Parallel()
	j := newJobs(1)
	for range 2 {
		j.add(job{})
	}
	if n := len(j.added); n != 1 {
		t.Errorf("told %d times that jobs were added, want once", n)
	}
}

func Test_jobs_View(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		j, began := newJobs(1), time.Now()
		lanes := []Lane{{Routine: "a"}, {Item: 1}, {Place: talk.Channel("c9")}, {Place: talk.OwnerDM}}
		for _, l := range slices.Backward(lanes) {
			j.Begin(l)
		}
		for _, l := range lanes {
			j.Begin(l)
			time.Sleep(time.Minute)
		}
		j.add(job{lane: Lane{Item: 2}})
		first, second, member := j.GiveRoomWhileAsking(lanes[1], true), j.GiveRoomWhileAsking(lanes[1], true), j.GiveRoomWhileAsking(lanes[2], false)
		shows := func(asking bool, owner int) {
			t.Helper()
			want := View{Waiting: 1, AskingOwner: owner}
			for i, l := range lanes {
				want.Running = append(want.Running, Running{l, began.Add(time.Duration(i) * time.Minute), asking && i == 1})
			}
			if got := j.View(); !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		}
		shows(true, 2)
		first()
		shows(true, 1)
		second()
		shows(false, 0)
		member()
	})
}
