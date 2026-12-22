// Package schedule はルーティンを動かす時刻かを決める。
package schedule

import (
	"slices"
	"time"
)

// Spec は「every おき」か「毎日（days の曜日だけ）at に」のどちらか。
type Spec struct {
	Every time.Duration
	// At は "15:04" 形式。
	At string
	// Days は time.Weekday の値（0=日曜）。空なら毎日。
	Days []int
}

// catchUp は at の時刻を過ぎてからこの時間までに起きていれば、その日の分を動かす。
// 外すと、時刻ちょうどに眠っていたマシンでは定時のルーティンが一度も動かなくなる。
const catchUp = time.Hour

// Due は last に最後に動かした spec を now に動かすべきかを返す。
func Due(spec Spec, last, now time.Time) bool {
	if spec.Every > 0 {
		return last.IsZero() || now.Sub(last) >= spec.Every
	}
	at, err := time.ParseInLocation("15:04", spec.At, now.Location())
	if err != nil {
		return false
	}
	if len(spec.Days) > 0 && !slices.Contains(spec.Days, int(now.Weekday())) {
		return false
	}
	target := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if now.Before(target) || now.Sub(target) > catchUp {
		return false
	}
	return last.Before(target)
}
