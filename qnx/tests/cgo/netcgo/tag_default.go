//go:build !netcgo

package main

// netcgoTag reports whether the program was built with -tags netcgo, which
// makes net prefer the C library's resolver.
const netcgoTag = false
