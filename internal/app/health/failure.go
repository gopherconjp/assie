package health

import (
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

type failureKey struct {
	at   time.Time
	kind string
}

func (f Failure) key() failureKey {
	return failureKey{at: f.At.UTC(), kind: f.Kind}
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
	index := map[failureKey]int{}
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
		if filled[i].Status == "" {
			filled[i].Status = Unchecked
		}
	}
	return filled
}
