// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nto

import (
	"strconv"
	"strings"
	"testing"
)

// layoutStructs maps every structure that qnx/tests/neutrino/sizes.c
// describes to the Go type generated from it, member by member. TestLayout
// and TestCrossLayout compare the Go types with the C compiler's numbers
// through it. TestLayout runs on the target. TestCrossLayout runs on the
// build host, for both architectures.
var layoutStructs = []layoutStruct{
	{"struct _msg_info", "MsgInfo", []layoutMember{
		{"nd", "Nd", 0}, {"srcnd", "Srcnd", 0}, {"pid", "Pid", 0}, {"tid", "Tid", 0}, {"chid", "Chid", 0},
		{"scoid", "Scoid", 0}, {"coid", "Coid", 0}, {"priority", "Priority", 0}, {"flags", "Flags", 0},
		{"msglen", "Msglen", 0}, {"srcmsglen", "Srcmsglen", 0}, {"dstmsglen", "Dstmsglen", 0}, {"type_id", "Id", 0}}},
	{"struct _msg_info_hdr", "MsgInfoHdr", []layoutMember{
		{"nd", "Nd", 0}, {"pid", "Pid", 0}, {"chid", "Chid", 0}, {"scoid", "Scoid", 0}, {"coid", "Coid", 0}}},
	{"struct _pulse", "Pulse", []layoutMember{
		{"type", "Type", 0}, {"subtype", "Subtype", 0}, {"code", "Code", 0}, {"value", "Value", 0}, {"scoid", "Scoid", 0}}},
	{"name_attach_t", "NameAttach", []layoutMember{{"dpp", "Dpp", 0}, {"chid", "Chid", 0}, {"mntid", "Mntid", 0}}},
	{"sigset_t", "Sigset", nil},
	{"struct _io_connect", "IoConnect", []layoutMember{
		{"type", "Type", 0}, {"subtype", "Subtype", 0}, {"file_type", "File_type", 0}, {"reply_max", "Reply_max", 0},
		{"entry_max", "Entry_max", 0}, {"handle", "Handle", 0}, {"ioflag", "Ioflag", 0}, {"mode", "Mode", 0},
		{"sflag", "Sflag", 0}, {"access", "Access", 0}, {"dirfd", "Dirfd", 0}, {"path_len", "Path_len", 0},
		{"eflag", "Eflag", 0}, {"extra_type", "Extra_type", 0}, {"extra_len", "Extra_len", 0}, {"path", "Path", 0}}},
	{"struct _io_read", "IoRead", []layoutMember{
		{"type", "Type", 0}, {"combine_len", "Len", 0}, {"nbytes", "Nbytes", 0}, {"xtype", "Xtype", 0}}},
	{"struct _io_write", "IoWrite", []layoutMember{
		{"type", "Type", 0}, {"combine_len", "Len", 0}, {"nbytes", "Nbytes", 0}, {"xtype", "Xtype", 0}}},
	{"struct _io_stat", "IoStat", []layoutMember{{"type", "Type", 0}, {"combine_len", "Len", 0}, {"format", "Zero", 0}}},
	{"struct _io_close", "IoClose", []layoutMember{{"type", "Type", 0}, {"combine_len", "Len", 0}}},
	{"struct _io_dup", "IoDup", []layoutMember{
		{"type", "Type", 0}, {"combine_len", "Len", 0}, {"info", "Info", 0}, {"handle", "Handle", 0}}},
	{"struct _io_devctl", "IoDevctl", []layoutMember{{"type", "Type", 0}, {"dcmd", "Dcmd", 0}, {"nbytes", "Nbytes", 0}}},
	{"struct _io_lseek", "IoLseek", []layoutMember{
		{"type", "Type", 0}, {"whence", "Whence", 0}, {"flags", "Flags", 0}, {"offset", "Offset", 0}}},
	{"struct _xtype_offset", "XtypeOffset", []layoutMember{{"offset", "Offset", 0}}},
	{"struct stat", "Stat", []layoutMember{
		{"st_ino", "Ino", 0}, {"st_size", "Size", 0}, {"st_dev", "Dev", 0}, {"st_rdev", "Rdev", 0}, {"st_uid", "Uid", 0},
		{"st_gid", "Gid", 0}, {"st_mode", "Mode", 0}, {"st_nlink", "Nlink", 0}, {"st_blocksize", "Blocksize", 0},
		{"st_nblocks", "Nblocks", 0}, {"st_blksize", "Blksize", 0}, {"st_blocks", "Blocks", 0}, {"st_mtim", "Mtime", 0},
		{"st_atim", "Atime", 0}, {"st_ctim", "Ctime", 0}}},
	{"struct __stat_t64_2008", "Stat64_2008", []layoutMember{
		{"st_mode", "Mode", 0}, {"st_size", "Size", 0}, {"st_mtim", "Mtime", 0}, {"st_ctim", "Ctime", 0}}},
	// The members of struct sigevent after sigev_notify are in unions,
	// which cgo makes byte arrays. The package reaches them through the
	// SIGEV_*_OFF constants, which TestLayoutConstants checks against these.
	{"struct sigevent", "Sigevent", []layoutMember{
		{"sigev_notify", "Notify", 0}, {"sigev_coid", "X__sigev_un1", 0}, {"sigev_handle", "X__sigev_un1", 0},
		{"sigev_value", "Value", 0}, {"sigev_code", "X__sigev_un2", 0}, {"sigev_priority", "X__sigev_un2", 2}}},
	{"struct iovec", "Iovec", []layoutMember{{"iov_base", "Base", 0}, {"iov_len", "Len", 0}}},
	{"struct dirent", "Dirent", []layoutMember{
		{"d_ino", "Ino", 0}, {"d_offset", "Offset", 0}, {"d_reclen", "Reclen", 0}, {"d_namelen", "Namelen", 0},
		{"d_name", "Name", 0}}},
	{"struct _io_notify", "IoNotify", []layoutMember{
		{"type", "Type", 0}, {"action", "Action", 0}, {"flags", "Flags", 0}, {"event", "Event", 0}, {"mgr", "Mgr", 0},
		{"flags_extra_mask", "Flags_extra_mask", 0}, {"flags_exten", "Flags_exten", 0}, {"nfds", "Nfds", 0},
		{"fd_first", "Fd_first", 0}, {"nfds_ready", "Nfds_ready", 0}, {"timo", "Timo", 0}}},
	{"struct _io_notify_reply", "IoNotifyReply", []layoutMember{
		{"zero", "Zero", 0}, {"flags", "Flags", 0}, {"flags2", "Flags2", 0}, {"event", "Event", 0}, {"mgr", "Mgr", 0},
		{"timo", "Timo", 0}}},
	{"struct _io_devctl_reply", "IoDevctlReply", []layoutMember{{"ret_val", "Val", 0}, {"nbytes", "Nbytes", 0}}},
	{"struct _io_chmod", "IoChmod", []layoutMember{{"type", "Type", 0}, {"mode", "Mode", 0}}},
	{"struct _io_chown", "IoChown", []layoutMember{{"type", "Type", 0}, {"gid", "Gid", 0}, {"uid", "Uid", 0}}},
	{"struct __utimbuf32", "Utimbuf32", []layoutMember{{"_actime", "X_actime", 0}, {"_modtime", "X_modtime", 0}}},
	{"struct _io_utime", "IoUtime", []layoutMember{{"type", "Type", 0}, {"cur_flag", "Cur_flag", 0}, {"times", "Times", 0}}},
	{"struct _io_utime64", "IoUtime64", []layoutMember{
		{"type", "Type", 0}, {"atime_s", "Atime_s", 0}, {"atime_ns", "Atime_ns", 0}, {"mtime_s", "Mtime_s", 0},
		{"mtime_ns", "Mtime_ns", 0}}},
	{"struct sched_param", "SchedParam", []layoutMember{
		{"sched_priority", "Priority", 0}, {"sched_curpriority", "Curpriority", 0}, {"__ss_un", "X__ss_un", 0}}},
	{"struct _client_info", "ClientInfo", []layoutMember{
		{"nd", "Nd", 0}, {"pid", "Pid", 0}, {"sid", "Sid", 0}, {"flags", "Flags", 0}, {"cred", "Cred", 0}}},
	{"struct _cred_info", "CredInfo", []layoutMember{
		{"ruid", "Ruid", 0}, {"euid", "Euid", 0}, {"suid", "Suid", 0}, {"rgid", "Rgid", 0}, {"egid", "Egid", 0},
		{"sgid", "Sgid", 0}, {"ngroups", "Ngroups", 0}, {"grouplist", "Grouplist", 0}}},
	{"struct _client_able", "ClientAble", []layoutMember{
		{"ability", "Ability", 0}, {"flags", "Flags", 0}, {"range_lo", "Lo", 0}, {"range_hi", "Hi", 0}}},
	{"struct _io_pathconf", "IoPathconf", []layoutMember{
		{"type", "Type", 0}, {"combine_len", "Len", 0}, {"name", "Name", 0}}},
}

type layoutStruct struct {
	C, Go   string
	Members []layoutMember
}

type layoutMember struct {
	C, Go string  // the C member and the Go field that holds it
	Add   uintptr // where the member starts within the field
}

// goLayout answers questions about the Go types. It gives the size of a
// type and the offset of a field in it.
type goLayout interface {
	size(goType string) (uintptr, bool)
	offset(goType, field string) (uintptr, bool)
}

// compareLayout compares the "size STRUCT N" and "offset STRUCT MEMBER N"
// lines of sizes.c (out) with the Go types, and returns the number of
// lines compared.
func compareLayout(t *testing.T, what string, out string, g goLayout) int {
	t.Helper()
	byC := make(map[string]layoutStruct)
	for _, s := range layoutStructs {
		byC[s.C] = s
	}
	seen := map[string]bool{}
	checked := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			t.Fatalf("%s: bad line %q", what, line)
		}
		n, err := strconv.ParseUint(f[len(f)-1], 10, 64)
		if err != nil {
			t.Fatalf("%s: bad line %q", what, line)
		}
		switch f[0] {
		case "size":
			name := strings.Join(f[1:len(f)-1], " ")
			s, ok := byC[name]
			if !ok {
				t.Errorf("%s: no Go type for %s", what, name)
				continue
			}
			seen[name] = true
			if got, ok := g.size(s.Go); !ok || got != uintptr(n) {
				t.Errorf("%s: sizeof(%s): C %d, Go %s %d (found: %v)", what, name, n, s.Go, got, ok)
			}
		case "offset":
			name := strings.Join(f[1:len(f)-2], " ")
			member := f[len(f)-2]
			s := byC[name]
			var m *layoutMember
			for i := range s.Members {
				if s.Members[i].C == member {
					m = &s.Members[i]
				}
			}
			if m == nil {
				t.Errorf("%s: no Go field for %s.%s", what, name, member)
				continue
			}
			seen[name+"."+member] = true
			if got, ok := g.offset(s.Go, m.Go); !ok || got+m.Add != uintptr(n) {
				t.Errorf("%s: offsetof(%s, %s): C %d, Go %s.%s+%d = %d (found: %v)", what, name, member, n, s.Go, m.Go, m.Add, got+m.Add, ok)
			}
		default:
			t.Fatalf("%s: bad line %q", what, line)
		}
		checked++
	}
	for _, s := range layoutStructs {
		if !seen[s.C] {
			t.Errorf("%s: sizes.c does not print %s", what, s.C)
		}
		for _, m := range s.Members {
			if !seen[s.C+"."+m.C] {
				t.Errorf("%s: sizes.c does not print %s.%s", what, s.C, m.C)
			}
		}
	}
	return checked
}
