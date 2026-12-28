package health

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestFailure_ID(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 24, 9, 0, 0, 5, time.UTC)
	f := Failure{At: at, Kind: "send"}
	same := Failure{At: at.In(time.FixedZone("JST", 9*60*60)), Kind: "send", Status: Resolved}
	if len(f.ID()) != 2*idBytes || f.ID() != same.ID() {
		t.Errorf("the ID must not change with the zone and the status: %q %q", f.ID(), same.ID())
	}
	for _, other := range []Failure{{At: at.Add(1), Kind: "send"}, {At: at, Kind: "reflect"}} {
		if other.ID() == f.ID() {
			t.Errorf("%+v has the same ID", other)
		}
	}
}

func TestMergeFailures(t *testing.T) {
	t.Parallel()
	at := func(minute int) time.Time { return time.Date(2026, 12, 24, 9, minute, 0, 0, time.UTC) }
	jst := at(1).In(time.FixedZone("JST", 9*60*60))
	many := make([]Failure, keepFailures)
	for i := range many {
		many[i] = Failure{At: at(i + 1), Kind: "send"}
	}
	for _, c := range []struct {
		name                string
		older, newer, merge []Failure
	}{
		{"nothing", nil, nil, nil},
		{"the newer status wins", []Failure{{At: at(1), Kind: "a", Status: Fixing}}, []Failure{{At: jst, Kind: "a", Status: Resolved}}, []Failure{{At: at(1), Kind: "a", Status: Resolved}}},
		{"back to unchecked", []Failure{{At: at(1), Kind: "a", Status: Resolved}}, []Failure{{At: at(1), Kind: "a", Status: Unchecked}}, []Failure{{At: at(1), Kind: "a", Status: Unchecked}}},
		{"no status keeps the old one", []Failure{{At: at(1), Kind: "a", Status: Resolved}}, []Failure{{At: at(1), Kind: "a"}}, []Failure{{At: at(1), Kind: "a", Status: Resolved}}},
		{"the same kind again is another failure", []Failure{{At: at(1), Kind: "a", Status: Resolved}}, []Failure{{At: at(2), Kind: "a"}}, []Failure{{At: at(1), Kind: "a", Status: Resolved}, {At: at(2), Kind: "a"}}},
		{"in the order of time", []Failure{{At: at(3), Kind: "a"}}, []Failure{{At: at(1), Kind: "b"}}, []Failure{{At: at(1), Kind: "b"}, {At: at(3), Kind: "a"}}},
		{"a dropped failure does not come back", many, []Failure{{At: at(0), Kind: "old", Status: Resolved}}, many},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(c.merge, MergeFailures(c.older, c.newer)); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}
