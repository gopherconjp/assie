package a

var rows = []spec{
	{name: "a", tags: []string{"x"}},
	{ // want `^テストデータの 1 件は 1 行で書く`
		name: "b",
		tags: []string{"x"},
	},
	{name: "c", // want `^テストデータの 1 件は 1 行で書く`
		tags: []string{"x"}},
}

var pointers = []*spec{
	{name: "a"},
	{ // want `^テストデータの 1 件は 1 行で書く`
		name: "b",
	},
	&spec{ // want `^テストデータの 1 件は 1 行で書く`
		name: "c",
	},
}

var named = specs{
	{ // want `^テストデータの 1 件は 1 行で書く`
		name: "a",
	},
}

var byName = map[string]spec{
	"a": {name: "a"},
	"b": { // want `^テストデータの 1 件は 1 行で書く`
		name: "b",
	},
}

var needsLines = []spec{
	{name: "func", run: func() int {
		return 1
	}},
	{name: `raw
string`},
	{name: "rows", all: []spec{
		{name: "x"},
		{name: "y"},
	}},
	{name: "values", tags: []string{ // want `^テストデータの 1 件は 1 行で書く`
		"x",
		"y",
	}},
}

var values = [][]string{
	{"x", "y"},
	{ // want `^テストデータの 1 件は 1 行で書く`
		"x",
		"y",
	},
}

var nested = map[string][]spec{
	"a": {
		{name: "a"},
		{ // want `^テストデータの 1 件は 1 行で書く`
			name: "b",
		},
	},
}

var single = spec{ // want `^テストデータの構造体は 1 行で書く`
	name: "a",
	tags: []string{"x"},
}

var tree = spec{
	name: "a",
	next: &spec{ // want `^テストデータの構造体は 1 行で書く`
		name: "b",
	},
}

var table = spec{
	name: "a",
	all: []spec{
		{name: "b"},
	},
}

func one() int { return 1 }

var mock = spec{
	name: "a",
	run:  one,
}

var joined = []string{
	"a",
	"b" + // want `^テストデータの 1 件は 1 行で書く`
		"c",
}
