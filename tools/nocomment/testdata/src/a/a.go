package a // want "コメントは書かず"

import _ "embed"

//go:embed a.go
var self string

/* block */ // want "コメントは書かず" "コメントは書かず"

func f() int { //nolint:revive
	return len(self) /* inline */ // want "コメントは書かず" "コメントは書かず"
}
