package a

type Bot struct{}

func (*Bot) Close() error { return nil }

func (*Bot) onReady() {}

func (*Bot) finished() {} // want `finished は処理をする関数なので、動詞から始める`

func (*Bot) init() {} // want `init は処理をする関数なので、動詞から始める`

func (*Bot) Name() string { return "" }

func (*Bot) GetName() string { return "" } // want `GetName は値を返すので、Get を外して`

func (*Bot) Getaway() string { return "" }

func init() {}

func Run() {}

func hangUp() {}

func SendDM() {}

func DMOwner() error { return nil } // want `"dm" が動詞なら`

func running() {} // want `"running" が動詞なら`

func outageOver() (err error) { return nil } // want `"outage" が動詞なら`

func parse() (int, error) { return 0, nil }

func getPair() (a, b int) { return 0, 0 } // want `getPair は値を返すので`

func failure() *Bot { return nil }
