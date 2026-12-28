package assistant

import (
	"slices"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

func Test_jobs_take(t *testing.T) {
	t.Parallel()
	channel := func(id string) lane { return lane{place: talk.Channel(id)} }
	ownerDM, guest, otherGuest := lane{place: talk.OwnerDM}, lane{place: talk.Guest("c", "98")}, lane{place: talk.Guest("c", "99")}
	for _, c := range []struct {
		name    string
		waiting []lane
		want    []lane
	}{
		{"one at a time in a place", []lane{channel("a"), channel("a"), channel("b")}, []lane{channel("a"), channel("b")}},
		{"up to the limit", []lane{channel("a"), {item: 1}, {item: 2}}, []lane{channel("a"), {item: 1}}},
		{"owners DM is not held back by the limit", []lane{channel("a"), channel("b"), channel("c"), ownerDM}, []lane{channel("a"), channel("b"), ownerDM}},
		{"guests run one at a time", []lane{guest, otherGuest, channel("a"), channel("b")}, []lane{guest, channel("a"), channel("b")}},
		{"people in one channel are apart", []lane{channel("a"), {place: talk.Member("a", "21")}}, []lane{channel("a"), {place: talk.Member("a", "21")}}},
	} {
		j := newJobs(2)
		j.start(lane{routine: "a"})
		for _, l := range c.waiting {
			j.add(job{lane: l})
		}
		var got []lane
		for next, ok := j.take(); ok; next, ok = j.take() {
			got = append(got, next.lane)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func Test_jobs_giveRoomWhileAsking(t *testing.T) {
	t.Parallel()
	j := newJobs(1)
	first, second := lane{item: 1}, lane{item: 2}
	takes := func(want lane) {
		t.Helper()
		if got, _ := j.take(); got.lane != want {
			t.Errorf("took %+v, want %+v", got.lane, want)
		}
	}
	for _, l := range []lane{first, second, second, first} {
		j.add(job{lane: l})
	}
	takes(first)
	takes(lane{})
	answered, also := j.giveRoomWhileAsking(first, true), j.giveRoomWhileAsking(first, true)
	takes(second)
	answered()
	j.finish(second)
	takes(second)
	also()
	third := lane{item: 3}
	j.add(job{lane: third})
	takes(lane{})
	j.finish(second)
	takes(lane{})
	asking := j.giveRoomWhileAsking(first, true)
	takes(third)
	j.finish(third)
	asking()
	late := j.giveRoomWhileAsking(first, true)
	j.finish(first)
	takes(first)
	late()
	j.add(job{lane: second})
	takes(lane{})
	j.giveRoomWhileAsking(lane{item: 9}, true)()
}
