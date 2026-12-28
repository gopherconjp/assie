package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

const errorsInChannel = "チャンネルの会話と、終わった作業からは、エラーの一覧と状態を扱えません"

type troubles struct {
	st     *store.Store
	log    *slog.Logger
	record string
	logged func() []health.Failure
}

type errorView struct {
	ID     string               `json:"id"`
	At     time.Time            `json:"at"`
	Kind   string               `json:"kind"`
	Status health.FailureStatus `json:"status"`
}

func (tr *troubles) list(*turn) (string, error) {
	failures, err := tr.known()
	if err != nil {
		return "", err
	}
	views := make([]errorView, len(failures))
	for i, f := range failures {
		views[len(views)-1-i] = errorView{ID: f.ID(), At: localSecond(f.At), Kind: f.Kind, Status: f.ShownStatus()}
	}
	return indented(views)
}

func (tr *troubles) mark(_ context.Context, _ *turn, args query.MarkErrorsArgs) (string, error) {
	status := health.FailureStatus(args.Status)
	if !slices.Contains(health.FailureStatuses, status) {
		return "", fmt.Errorf("知らない状態です: %q（使えるのは %v）", args.Status, health.FailureStatuses)
	}
	if len(args.ErrorIDs) == 0 {
		return "", errors.New("エラーの ID がありません")
	}
	known, err := tr.known()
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
	err = tr.st.Update(func(s *store.State) bool {
		s.ErrorMarks = marksOf(health.MergeFailures(failuresOf(s.ErrorMarks), marked))
		return true
	})
	if err != nil {
		return "", fmt.Errorf("状態を保存できませんでした。もう一度試してください: %w", err)
	}
	tr.log.Info("mark errors", "status", status, "ids", args.ErrorIDs)
	return fmt.Sprintf("%d 件のエラーの状態を %s にしました。見張りが動いていれば、2 分ほどで画面に出ます。", len(marked), status), nil
}

func (tr *troubles) marked() []health.Failure {
	var logged []health.Failure
	if tr.logged != nil {
		logged = tr.logged()
	}
	var marks []health.Failure
	tr.st.View(func(s store.State) { marks = failuresOf(s.ErrorMarks) })
	return health.MergeFailures(logged, marks)
}

func (tr *troubles) known() ([]health.Failure, error) {
	recorded, err := health.RecordedFailures(tr.record)
	if err != nil {
		return nil, fmt.Errorf("見張りの記録を読めません: %w", err)
	}
	return health.MergeFailures(recorded, tr.marked()), nil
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
