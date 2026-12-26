package a

type embedded struct{}

type atLimit struct {
	a, b, c, d, e, f, g, h, i, j, k, l, m, n int
	embedded
}

type overByNames struct { // want "フィールドが 16 個ある"
	a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p int
}

type overByEmbedding struct { // want "フィールドが 16 個ある"
	a, b, c, d, e, f, g, h, i, j, k, l, m, n, o int
	embedded
}

type nested struct {
	inner struct { // want "フィールドが 16 個ある"
		a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p int
	}
}
