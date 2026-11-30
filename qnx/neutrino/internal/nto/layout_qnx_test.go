// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build qnx

package nto

import (
	"flag"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

var sizesProg = flag.String("sizes", "", "path of qnx/tests/neutrino/sizes built for this target")

type layout struct {
	size    uintptr
	offsets map[string]uintptr
}

// goLayouts gives, for each C structure that sizes.c describes, the size
// and member offsets of the Go type generated from it.
func goLayouts() map[string]layout {
	var mi MsgInfo
	var mh MsgInfoHdr
	var p Pulse
	var na NameAttach
	var ss Sigset
	var cn IoConnect
	var rd IoRead
	var wr IoWrite
	var st IoStat
	var cl IoClose
	var dp IoDup
	var dc IoDevctl
	var ls IoLseek
	var xo XtypeOffset
	var s Stat
	var s64 Stat64_2008
	return map[string]layout{
		"struct _msg_info": {unsafe.Sizeof(mi), map[string]uintptr{
			"nd": unsafe.Offsetof(mi.Nd), "srcnd": unsafe.Offsetof(mi.Srcnd), "pid": unsafe.Offsetof(mi.Pid),
			"tid": unsafe.Offsetof(mi.Tid), "chid": unsafe.Offsetof(mi.Chid), "scoid": unsafe.Offsetof(mi.Scoid),
			"coid": unsafe.Offsetof(mi.Coid), "priority": unsafe.Offsetof(mi.Priority), "flags": unsafe.Offsetof(mi.Flags),
			"msglen": unsafe.Offsetof(mi.Msglen), "srcmsglen": unsafe.Offsetof(mi.Srcmsglen),
			"dstmsglen": unsafe.Offsetof(mi.Dstmsglen), "type_id": unsafe.Offsetof(mi.Id)}},
		"struct _msg_info_hdr": {unsafe.Sizeof(mh), map[string]uintptr{
			"nd": unsafe.Offsetof(mh.Nd), "pid": unsafe.Offsetof(mh.Pid), "chid": unsafe.Offsetof(mh.Chid),
			"scoid": unsafe.Offsetof(mh.Scoid), "coid": unsafe.Offsetof(mh.Coid)}},
		"struct _pulse": {unsafe.Sizeof(p), map[string]uintptr{
			"type": unsafe.Offsetof(p.Type), "subtype": unsafe.Offsetof(p.Subtype), "code": unsafe.Offsetof(p.Code),
			"value": unsafe.Offsetof(p.Value), "scoid": unsafe.Offsetof(p.Scoid)}},
		"name_attach_t": {unsafe.Sizeof(na), map[string]uintptr{
			"dpp": unsafe.Offsetof(na.Dpp), "chid": unsafe.Offsetof(na.Chid), "mntid": unsafe.Offsetof(na.Mntid)}},
		"sigset_t": {unsafe.Sizeof(ss), nil},
		"struct _io_connect": {unsafe.Sizeof(cn), map[string]uintptr{
			"type": unsafe.Offsetof(cn.Type), "subtype": unsafe.Offsetof(cn.Subtype), "file_type": unsafe.Offsetof(cn.File_type),
			"reply_max": unsafe.Offsetof(cn.Reply_max), "entry_max": unsafe.Offsetof(cn.Entry_max),
			"handle": unsafe.Offsetof(cn.Handle), "ioflag": unsafe.Offsetof(cn.Ioflag), "mode": unsafe.Offsetof(cn.Mode),
			"sflag": unsafe.Offsetof(cn.Sflag), "access": unsafe.Offsetof(cn.Access), "dirfd": unsafe.Offsetof(cn.Dirfd),
			"path_len": unsafe.Offsetof(cn.Path_len), "eflag": unsafe.Offsetof(cn.Eflag),
			"extra_type": unsafe.Offsetof(cn.Extra_type), "extra_len": unsafe.Offsetof(cn.Extra_len),
			"path": unsafe.Offsetof(cn.Path)}},
		"struct _io_read": {unsafe.Sizeof(rd), map[string]uintptr{
			"type": unsafe.Offsetof(rd.Type), "combine_len": unsafe.Offsetof(rd.Len),
			"nbytes": unsafe.Offsetof(rd.Nbytes), "xtype": unsafe.Offsetof(rd.Xtype)}},
		"struct _io_write": {unsafe.Sizeof(wr), map[string]uintptr{
			"type": unsafe.Offsetof(wr.Type), "combine_len": unsafe.Offsetof(wr.Len),
			"nbytes": unsafe.Offsetof(wr.Nbytes), "xtype": unsafe.Offsetof(wr.Xtype)}},
		"struct _io_stat": {unsafe.Sizeof(st), map[string]uintptr{
			"type": unsafe.Offsetof(st.Type), "combine_len": unsafe.Offsetof(st.Len), "format": unsafe.Offsetof(st.Zero)}},
		"struct _io_close": {unsafe.Sizeof(cl), map[string]uintptr{
			"type": unsafe.Offsetof(cl.Type), "combine_len": unsafe.Offsetof(cl.Len)}},
		"struct _io_dup": {unsafe.Sizeof(dp), map[string]uintptr{
			"type": unsafe.Offsetof(dp.Type), "combine_len": unsafe.Offsetof(dp.Len),
			"info": unsafe.Offsetof(dp.Info), "handle": unsafe.Offsetof(dp.Handle)}},
		"struct _io_devctl": {unsafe.Sizeof(dc), map[string]uintptr{
			"type": unsafe.Offsetof(dc.Type), "dcmd": unsafe.Offsetof(dc.Dcmd), "nbytes": unsafe.Offsetof(dc.Nbytes)}},
		"struct _io_lseek": {unsafe.Sizeof(ls), map[string]uintptr{
			"type": unsafe.Offsetof(ls.Type), "whence": unsafe.Offsetof(ls.Whence),
			"flags": unsafe.Offsetof(ls.Flags), "offset": unsafe.Offsetof(ls.Offset)}},
		"struct _xtype_offset": {unsafe.Sizeof(xo), map[string]uintptr{"offset": unsafe.Offsetof(xo.Offset)}},
		"struct stat": {unsafe.Sizeof(s), map[string]uintptr{
			"st_ino": unsafe.Offsetof(s.Ino), "st_size": unsafe.Offsetof(s.Size), "st_dev": unsafe.Offsetof(s.Dev),
			"st_rdev": unsafe.Offsetof(s.Rdev), "st_uid": unsafe.Offsetof(s.Uid), "st_gid": unsafe.Offsetof(s.Gid),
			"st_mode": unsafe.Offsetof(s.Mode), "st_nlink": unsafe.Offsetof(s.Nlink),
			"st_blocksize": unsafe.Offsetof(s.Blocksize), "st_nblocks": unsafe.Offsetof(s.Nblocks),
			"st_blksize": unsafe.Offsetof(s.Blksize), "st_blocks": unsafe.Offsetof(s.Blocks),
			"st_mtim": unsafe.Offsetof(s.Mtime), "st_atim": unsafe.Offsetof(s.Atime), "st_ctim": unsafe.Offsetof(s.Ctime)}},
		"struct __stat_t64_2008": {unsafe.Sizeof(s64), map[string]uintptr{
			"st_mode": unsafe.Offsetof(s64.Mode), "st_size": unsafe.Offsetof(s64.Size),
			"st_mtim": unsafe.Offsetof(s64.Mtime), "st_ctim": unsafe.Offsetof(s64.Ctime)}},
	}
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
	want := goLayouts()
	seen := map[string]bool{}
	checked := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			t.Fatalf("bad line %q", line)
		}
		n, err := strconv.ParseUint(f[len(f)-1], 10, 64)
		if err != nil {
			t.Fatalf("bad line %q", line)
		}
		switch f[0] {
		case "size":
			name := strings.Join(f[1:len(f)-1], " ")
			l, ok := want[name]
			if !ok {
				t.Errorf("no Go type for %s", name)
				continue
			}
			seen[name] = true
			if l.size != uintptr(n) {
				t.Errorf("sizeof(%s): C %d, Go %d", name, n, l.size)
			}
		case "offset":
			name := strings.Join(f[1:len(f)-2], " ")
			member := f[len(f)-2]
			off, ok := want[name].offsets[member]
			if !ok {
				t.Errorf("no Go field for %s.%s", name, member)
				continue
			}
			seen[name+"."+member] = true
			if off != uintptr(n) {
				t.Errorf("offsetof(%s, %s): C %d, Go %d", name, member, n, off)
			}
		default:
			t.Fatalf("bad line %q", line)
		}
		checked++
	}
	for name, l := range want {
		if !seen[name] {
			t.Errorf("sizes.c does not print %s", name)
		}
		for m := range l.offsets {
			if !seen[name+"."+m] {
				t.Errorf("sizes.c does not print %s.%s", name, m)
			}
		}
	}
	t.Logf("%d sizes and offsets of %d structures agree with the C compiler", checked, len(want))
}
