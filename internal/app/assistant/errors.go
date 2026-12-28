package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

const errorsInChannel = "チャンネルの会話と、終わった作業からは、エラーの一覧と状態を扱えません"

type errorView struct {
	ID     string               `json:"id"`
	At     time.Time            `json:"at"`
	Kind   string               `json:"kind"`
	Status health.FailureStatus `json:"status"`
}

func (a *Assistant) listErrors(*turn) (string, error) {
	failures, err := a.knownFailures()
	if err != nil {
		return "", err
	}
	views := make([]errorView, len(failures))
	for i, f := range failures {
		views[len(views)-1-i] = errorView{ID: f.ID(), At: localSecond(f.At), Kind: f.Kind, Status: cmp.Or(f.Status, health.Unchecked)}
	}
	return indented(views)
}

func (a *Assistant) markErrors(_ context.Context, _ *turn, args query.MarkErrorsArgs) (string, error) {
	status := health.FailureStatus(args.Status)
	if !slices.Contains(health.FailureStatuses, status) {
		return "", fmt.Errorf("知らない状態です: %q（使えるのは %s）", args.Status, statusNames())
	}
	if len(args.ErrorIDs) == 0 {
		return "", errors.New("エラーの ID がありません")
	}
	known, err := a.knownFailures()
	if err != nil {
		return "", err
	}
	marked := make([]health.Failure, len(args.ErrorIDs))
	for i, id := range args.ErrorIDs {
		found := slices.IndexFunc(known, func(f health.Failure) bool { return f.ID() == id })
		if found < 0 {
			return "", fmt.Errorf("ID が %q のエラーはありません。どの状態も変えていません。errors で ID を確かめてください", id)
		}
		marked[i] = known[found]
		marked[i].Status = status
	}
	err = a.st.Update(func(s *store.State) bool {
		s.ErrorMarks = marksOf(health.MergeFailures(failuresOf(s.ErrorMarks), marked))
		return true
	})
	if err != nil {
		return "", fmt.Errorf("状態を保存できませんでした。もう一度試してください: %w", err)
	}
	a.log.Info("mark errors", "status", status, "ids", args.ErrorIDs)
	return fmt.Sprintf("%d 件のエラーの状態を %s にしました。見張りが動いていれば、2 分ほどで画面に出ます。", len(marked), status), nil
}

func (a *Assistant) markedFailures() []health.Failure {
	var logged []health.Failure
	if a.process.sources.Failures != nil {
		logged = a.process.sources.Failures()
	}
	var marks []health.Failure
	a.st.View(func(s store.State) { marks = failuresOf(s.ErrorMarks) })
	return health.MergeFailures(logged, marks)
}

func (a *Assistant) knownFailures() ([]health.Failure, error) {
	recorded, err := health.RecordedFailures(filepath.Join(a.cfg.StateDir, health.RecordName))
	if err != nil {
		return nil, fmt.Errorf("見張りの記録を読めません: %w", err)
	}
	return health.MergeFailures(recorded, a.markedFailures()), nil
}

func failuresOf(marks []store.ErrorMark) []health.Failure {
	failures := make([]health.Failure, len(marks))
	for i, m := range marks {
		failures[i] = health.Failure{At: m.At, Kind: m.Kind, Status: health.FailureStatus(m.Status)}
	}
	return failures
}

func marksOf(failures []health.Failure) []store.ErrorMark {
	marks := make([]store.ErrorMark, len(failures))
	for i, f := range failures {
		marks[i] = store.ErrorMark{At: f.At, Kind: f.Kind, Status: string(f.Status)}
	}
	return marks
}

func statusNames() string {
	names := make([]string, len(health.FailureStatuses))
	for i, s := range health.FailureStatuses {
		names[i] = string(s)
	}
	return strings.Join(names, "・")
}
