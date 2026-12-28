package health

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
)

type FailureStatus string

const (
	Unchecked     FailureStatus = "unchecked"
	Investigating FailureStatus = "investigating"
	Fixing        FailureStatus = "fixing"
	Resolved      FailureStatus = "resolved"
)

var FailureStatuses = []FailureStatus{Unchecked, Investigating, Fixing, Resolved}

type Failure struct {
	At     time.Time     `json:"at"`
	Kind   string        `json:"kind"`
	Status FailureStatus `json:"status,omitempty"`
}

func (f Failure) key() Failure {
	return Failure{At: f.At.UTC(), Kind: f.Kind}
}

func (f Failure) ShownStatus() FailureStatus {
	return cmp.Or(f.Status, Unchecked)
}

const idBytes = 4

func (f Failure) ID() string {
	sum := sha256.Sum256([]byte(f.At.UTC().Format(time.RFC3339Nano) + " " + f.Kind))
	return hex.EncodeToString(sum[:idBytes])
}

const keepFailures = 20

func latest(fs []Failure) []Failure {
	return fs[max(0, len(fs)-keepFailures):]
}

func MergeFailures(older, newer []Failure) []Failure {
	var merged []Failure
	index := map[Failure]int{}
	for _, f := range slices.Concat(older, newer) {
		i, seen := index[f.key()]
		switch {
		case !seen:
			index[f.key()] = len(merged)
			merged = append(merged, f)
		case f.Status != "":
			merged[i].Status = f.Status
		}
	}
	slices.SortStableFunc(merged, func(a, b Failure) int { return a.At.Compare(b.At) })
	return latest(merged)
}

func withStatus(fs []Failure) []Failure {
	filled := slices.Clone(fs)
	for i := range filled {
		filled[i].Status = filled[i].ShownStatus()
	}
	return filled
}
