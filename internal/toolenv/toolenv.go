// Package toolenv makes the environment of the programs that Tifa runs as tools: the package
// manager, Node, Vite and tsc.
package toolenv

import (
	"slices"
	"strings"
)

// target lists the variables that choose the program Go builds, not the tools that build it. A
// cross build such as GOOS=linux tifa build sets them for the app. A tool that runs go itself,
// such as the prepare script of an app that runs go tool tifa gen, must build for this machine.
// The list is the architecture variables of go help environment.
var target = []string{
	"GOOS", "GOARCH",
	"GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
}

// Tool returns environ without the variables that choose the target of a Go build.
func Tool(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(target, name)
	})
}
