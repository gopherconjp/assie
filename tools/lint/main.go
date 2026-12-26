package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/golangci/golangci-lint/v2/pkg/commands"
	"github.com/golangci/golangci-lint/v2/pkg/exitcodes"

	_ "github.com/gopherconjp/assie/tools/lint/funcname"
	_ "github.com/gopherconjp/assie/tools/lint/nocomment"
	_ "github.com/gopherconjp/assie/tools/lint/onelinetestdata"
	_ "github.com/gopherconjp/assie/tools/lint/onetest"
	_ "github.com/gopherconjp/assie/tools/lint/tabletest"
	_ "github.com/gopherconjp/assie/tools/lint/testpair"
)

func main() {
	if err := commands.Execute(commands.BuildInfo{Version: "(devel)", GoVersion: runtime.Version()}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitcodes.Failure)
	}
}
