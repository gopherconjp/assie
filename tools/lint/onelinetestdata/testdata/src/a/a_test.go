package a

func one() int { return 1 }

func tables() {
	cases := []spec{
		{name: "a", tags: []string{"x"}},
		{ // want `^table の 1 要素は 1 行で書く`
			name: "b",
		},
		{name: "c", tags: []string{ // want `^table の 1 要素は 1 行で書く`
			"x",
		}},
		{name: "func", run: func() int {
			return 1
		}},
		{name: `raw
string`},
	}
	for range cases {
	}
	var pointers = []*spec{
		{name: "a"},
		&spec{ // want `^table の 1 要素は 1 行で書く`
			name: "b",
		},
	}
	for range pointers {
	}
	for range map[string]spec{
		"a": {name: "a"},
		"b": { // want `^table の 1 要素は 1 行で書く`
			name: "b",
		},
	} {
	}
	for range []string{
		"a",
		"b" + // want `^table の 1 要素は 1 行で書く`
			"c",
	} {
	}
	for range []struct {
		name string
		want int
	}{
		{"a", 1},
	} {
	}
}

func data() []any {
	want := []spec{ // want `^テストデータは composite literal 全体を 1 行で書く`
		{name: "a"},
	}
	named := specs{ // want `^テストデータは composite literal 全体を 1 行で書く`
		{name: "a"},
	}
	byName := map[string]int{ // want `^テストデータは composite literal 全体を 1 行で書く`
		"a": 1,
	}
	tree := &spec{ // want `^テストデータは composite literal 全体を 1 行で書く`
		name: "a",
		next: &spec{
			name: "b",
		},
	}
	mock := spec{
		name: "a",
		run:  one,
	}
	raw := []string{
		`a
b`,
	}
	return []any{want, named, byName, tree, mock, raw, spec{name: "a", all: []spec{{name: "b"}}}}
}
