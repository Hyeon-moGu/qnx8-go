module qnx8go/tests/eintrnet

go 1.27

// golang.org/x/sys has no qnx support upstream: build in a workspace
// that replaces it by the patched checkout (see main.go).
require golang.org/x/sys v0.45.0
