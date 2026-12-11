// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command gopie prints the address of its main function. pieseg.c
// starts it, built as a position-independent executable and with the
// default build mode.
package main

import (
	"fmt"
	"reflect"
)

func main() {
	fmt.Printf("main at %#x\n", reflect.ValueOf(main).Pointer())
}
