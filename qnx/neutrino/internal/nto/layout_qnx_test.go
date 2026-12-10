// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"flag"
	"os/exec"
	"reflect"
	"testing"
)

var sizesProg = flag.String("sizes", "", "path of qnx/tests/neutrino/sizes built for this target")

// goTypes are the types of layoutStructs, by name.
var goTypes = map[string]reflect.Type{
	"MsgInfo": reflect.TypeFor[MsgInfo](), "MsgInfoHdr": reflect.TypeFor[MsgInfoHdr](), "Pulse": reflect.TypeFor[Pulse](),
	"NameAttach": reflect.TypeFor[NameAttach](), "Sigset": reflect.TypeFor[Sigset](), "IoConnect": reflect.TypeFor[IoConnect](),
	"IoRead": reflect.TypeFor[IoRead](), "IoWrite": reflect.TypeFor[IoWrite](), "IoStat": reflect.TypeFor[IoStat](),
	"IoClose": reflect.TypeFor[IoClose](), "IoDup": reflect.TypeFor[IoDup](), "IoDevctl": reflect.TypeFor[IoDevctl](),
	"IoLseek": reflect.TypeFor[IoLseek](), "XtypeOffset": reflect.TypeFor[XtypeOffset](), "Stat": reflect.TypeFor[Stat](),
	"Stat64_2008": reflect.TypeFor[Stat64_2008](), "Sigevent": reflect.TypeFor[Sigevent](), "Iovec": reflect.TypeFor[Iovec](),
	"Dirent": reflect.TypeFor[Dirent](), "IoNotify": reflect.TypeFor[IoNotify](), "IoNotifyReply": reflect.TypeFor[IoNotifyReply](),
	"IoDevctlReply": reflect.TypeFor[IoDevctlReply](), "IoChmod": reflect.TypeFor[IoChmod](), "IoChown": reflect.TypeFor[IoChown](),
	"Utimbuf32": reflect.TypeFor[Utimbuf32](), "IoUtime": reflect.TypeFor[IoUtime](), "IoUtime64": reflect.TypeFor[IoUtime64](),
	"SchedParam": reflect.TypeFor[SchedParam](), "ClientInfo": reflect.TypeFor[ClientInfo](), "CredInfo": reflect.TypeFor[CredInfo](),
	"ClientAble": reflect.TypeFor[ClientAble](), "IoPathconf": reflect.TypeFor[IoPathconf](),
}

// reflectLayout is goLayout for the types compiled into this program.
type reflectLayout struct{}

func (reflectLayout) size(goType string) (uintptr, bool) {
	t, ok := goTypes[goType]
	if !ok {
		return 0, false
	}
	return t.Size(), true
}

func (reflectLayout) offset(goType, field string) (uintptr, bool) {
	t, ok := goTypes[goType]
	if !ok || t.Kind() != reflect.Struct {
		return 0, false
	}
	f, ok := t.FieldByName(field)
	return f.Offset, ok
}

// TestLayout compares the generated Go types with the C compiler's view
// of the same structures, printed on the target by sizes.c.
func TestLayout(t *testing.T) {
	if *sizesProg == "" {
		t.Skip("no -sizes program")
	}
	out, err := exec.Command(*sizesProg).Output()
	if err != nil {
		t.Fatalf("%s: %v", *sizesProg, err)
	}
	n := compareLayout(t, "this target", string(out), reflectLayout{})
	t.Logf("%d sizes and offsets of %d structures agree with the C compiler", n, len(layoutStructs))
}

// TestLayoutConstants checks that the offsets the package uses for the
// members of struct sigevent's unions are those of the table.
func TestLayoutConstants(t *testing.T) {
	var l reflectLayout
	for _, c := range []struct {
		name  string
		value uintptr
		field string
		add   uintptr
	}{
		{"SIGEV_NOTIFY_OFF", SIGEV_NOTIFY_OFF, "Notify", 0},
		{"SIGEV_COID_OFF", SIGEV_COID_OFF, "X__sigev_un1", 0},
		{"SIGEV_HANDLE_OFF", SIGEV_HANDLE_OFF, "X__sigev_un1", 0},
		{"SIGEV_VALUE_OFF", SIGEV_VALUE_OFF, "Value", 0},
		{"SIGEV_CODE_OFF", SIGEV_CODE_OFF, "X__sigev_un2", 0},
		{"SIGEV_PRIORITY_OFF", SIGEV_PRIORITY_OFF, "X__sigev_un2", 2},
	} {
		if off, ok := l.offset("Sigevent", c.field); !ok || off+c.add != c.value {
			t.Errorf("%s = %d, the field %s is at %d", c.name, c.value, c.field, off)
		}
	}
	if off, ok := l.offset("Dirent", "Name"); !ok || off != DIRENT_NAME_OFF {
		t.Errorf("DIRENT_NAME_OFF = %d, Dirent.Name at %d", DIRENT_NAME_OFF, off)
	}
}
