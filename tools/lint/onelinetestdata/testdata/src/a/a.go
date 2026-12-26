package a

type spec struct {
	name string
	tags []string
	run  func() int
	next *spec
	all  []spec
}

type specs []spec

var defaults = []spec{
	{
		name: "a",
	},
}
