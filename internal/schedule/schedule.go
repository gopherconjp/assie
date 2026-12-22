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
	// 時刻から catchUp までなら動かす。外すと、時刻ちょうどに眠っていたマシンで取りこぼす。
	// 長くすると、遅く起きた日や登録した直後に、朝のルーティンが夜に動く。
	const catchUp = time.Hour
	target := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	return !now.Before(target) && now.Sub(target) <= catchUp && last.Before(target)
}
