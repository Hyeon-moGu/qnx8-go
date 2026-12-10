// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !qnx

package nto

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"testing"
)

var cLayouts = flag.String("clayout", "", "directory with the output of sizes.c compiled with -DLAYOUT_ASM -S, one file per QNX architecture (x86_64.txt, aarch64le.txt)")

// typesLayout is goLayout for the types of a generated ztypes file, laid
// out by go/types for a GOARCH, as the gc compiler lays them out.
type typesLayout struct {
	scope *types.Scope
	sizes types.Sizes
}

func (l typesLayout) lookup(goType string) types.Type {
	obj := l.scope.Lookup(goType)
	if obj == nil {
		return nil
	}
	return obj.Type()
}

func (l typesLayout) size(goType string) (uintptr, bool) {
	t := l.lookup(goType)
	if t == nil {
		return 0, false
	}
	return uintptr(l.sizes.Sizeof(t)), true
}

func (l typesLayout) offset(goType, field string) (uintptr, bool) {
	t := l.lookup(goType)
	if t == nil {
		return 0, false
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return 0, false
	}
	var fields []*types.Var
	for i := range st.NumFields() {
		fields = append(fields, st.Field(i))
	}
	offs := l.sizes.Offsetsof(fields)
	for i, f := range fields {
		if f.Name() == field {
			return uintptr(offs[i]), true
		}
	}
	return 0, false
}

// TestCrossLayout runs on the build host. For each QNX architecture, it
// compares the generated Go types (ztypes_qnx_$GOARCH.go) with the
// numbers that the QNX C compiler for the architecture put into the
// assembly output of sizes.c. The Go types are laid out by go/types as gc
// lays them out for that GOARCH. The test needs no target, so it covers
// the architecture whose target is not at hand. scripts/gen-neutrino.sh
// runs it.
func TestCrossLayout(t *testing.T) {
	if *cLayouts == "" {
		t.Skip("no -clayout directory")
	}
	for _, a := range []struct{ goarch, qnx string }{{"amd64", "x86_64"}, {"arm64", "aarch64le"}} {
		c, err := os.ReadFile(filepath.Join(*cLayouts, a.qnx+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "ztypes_qnx_"+a.goarch+".go", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		sizes := types.SizesFor("gc", a.goarch)
		conf := types.Config{Sizes: sizes}
		pkg, err := conf.Check("nto", fset, []*ast.File{f}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := compareLayout(t, a.qnx, string(c), typesLayout{pkg.Scope(), sizes})
		t.Logf("%s: %d sizes and offsets of %d structures agree with the C compiler", a.qnx, n, len(layoutStructs))
	}
}
