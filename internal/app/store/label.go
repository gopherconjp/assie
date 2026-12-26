package store

func (k Kind) Label() string {
	switch k {
	case KindTask:
		return "やること"
	case KindDecide:
		return "決めること"
	case KindInfo:
		return "お知らせ"
	}
	return ""
}

func (s Status) Label() string {
	switch s {
	case StatusOpen:
		return "あなたの番"
	case StatusRunning:
		return "進めています"
	case StatusFailed:
		return "失敗"
	case StatusDone:
		return "完了"
	case StatusRejected:
		return "しない"
	}
	return string(s)
}
