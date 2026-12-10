package main

/*
#include <stdlib.h>
#include <sys/pathmgr.h>
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// The checks below run in a child process that changes its root directory
// to a scratch directory. That directory holds a separate
// /etc/resolv.conf, /etc/hosts, /etc/passwd and /etc/group. Both resolvers
// and the C library's user and group functions read those files. So the
// child can be pointed at a separate DNS server and at users the system
// does not have, without touching the system's configuration. The DNS
// server runs in the parent on 127.0.0.1 port 53, the only port a
// resolv.conf can name.
//
// socket() reaches the network stack through the node /dev/socket/FAMILY,
// so under the new root it fails with EAFNOSUPPORT. A path manager link
// (ln -sP) from the scratch directory's dev/socket to /dev/socket gives
// the child its sockets. The parent removes the link afterwards.

const chrootEnv = "NETCGO_CHROOT"

var chrootFiles = map[string]string{
	"etc/resolv.conf": "nameserver 127.0.0.1\noptions timeout:2 attempts:2\n",
	"etc/hosts":       "127.0.0.1 localhost\n192.0.2.20 filehost.cgonet.test\n",
	"etc/passwd": "root:x:0:0:root:/:/bin/sh\n" +
		"bignum:x:4294967294:4294967293:big ids:/home/bignum:/bin/sh\n" +
		"longgecos:x:2001:2001:" + strings.Repeat("g", 3000) + ",office:/home/long:/bin/sh\n" +
		"manygroups:x:2002:2002:many:/home/many:/bin/sh\n",
	"etc/group": "root::0:root\n" +
		"bigid::4294967293:bignum\n" +
		"longgecos::2001:\n" +
		"manygroups::2002:\n" +
		"biggroup::3000:" + members(700) + "\n" +
		manyGroups(),
}

const nManyGroups = 300

func members(n int) string {
	var m []string
	for i := range n {
		m = append(m, fmt.Sprintf("m%04d", i))
	}
	return strings.Join(m, ",")
}

func manyGroups() string {
	var b strings.Builder
	for i := range nManyGroups {
		fmt.Fprintf(&b, "g%03d::%d:manygroups\n", i, 3001+i)
	}
	return b.String()
}

// chrootChecks starts the DNS server, runs the child and checks which
// resolver sent each query the server received.
func chrootChecks() {
	const what = "lookups against a DNS server on the target, in a chroot"
	if os.Geteuid() != 0 {
		notRun(what, "chroot needs root")
		return
	}
	r, err := newResponder("127.0.0.1:53")
	if err != nil {
		notRun(what, "cannot serve DNS on 127.0.0.1:53: "+err.Error())
		return
	}
	defer r.close()
	dir, err := os.MkdirTemp("", "netcgo")
	if err != nil {
		check("scratch directory for the chroot", false, "%v", err)
		return
	}
	defer os.RemoveAll(dir)
	// The link is matched against the resolved path of the new root
	// (TMPDIR may be a symbolic link).
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		check("scratch directory for the chroot", false, "%v", err)
		return
	}
	link := filepath.Join(dir, "dev/socket")
	clink, ctarget := C.CString(link), C.CString("/dev/socket")
	defer C.free(unsafe.Pointer(clink))
	defer C.free(unsafe.Pointer(ctarget))
	if r, err := C.pathmgr_symlink(ctarget, clink); r != 0 {
		notRun(what, fmt.Sprintf("pathmgr_symlink: %d, %v", r, err))
		return
	}
	defer C.pathmgr_unlink(clink)
	for name, data := range chrootFiles {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			err = os.WriteFile(p, []byte(data), 0o644)
		}
		if err != nil {
			check("files for the chroot", false, "%v", err)
			return
		}
	}
	exe, err := os.Executable()
	if err != nil {
		check("own executable", false, "%v", err)
		return
	}
	fmt.Printf("chroot: child with root %s, DNS server on 127.0.0.1:53\n", dir)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), chrootEnv+"="+dir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	check("chroot: the child's checks", err == nil, "exit: %v", err)

	qs := r.queries()
	for _, q := range qs {
		fmt.Printf("dns query: %s %s edns=%v\n", q.name, typeName(q.typ), q.edns)
	}
	// from reports how the queries for name and one of the types were
	// sent. It returns "C" for queries without EDNS, "Go" for queries with
	// it, "both", or "none" if there was no query.
	from := func(name string, types ...uint16) string {
		c, g := false, false
		for _, q := range qs {
			if q.name == name && slices.Contains(types, q.typ) {
				if q.edns {
					g = true
				} else {
					c = true
				}
			}
		}
		switch {
		case c && g:
			return "both"
		case c:
			return "C"
		case g:
			return "Go"
		}
		return "none"
	}
	// "C" queries come from libsocket without EDNS(0). "Go" queries come
	// from the Go resolver of net.
	if netcgoTag {
		check("chroot: host queries by getaddrinfo (C)", from(hostName, typeA, typeAAAA) == "C", "%s", from(hostName, typeA, typeAAAA))
		check("chroot: CNAME query by res_nsearch (C)", from(aliasName, typeCNAME) == "C", "%s", from(aliasName, typeCNAME))
		check("chroot: PTR query by getnameinfo (C)", from(ptrName, typePTR) == "C", "%s", from(ptrName, typePTR))
	} else {
		check("chroot: host queries by Go's resolver", from(hostName, typeA, typeAAAA) == "Go", "%s", from(hostName, typeA, typeAAAA))
		check("chroot: alias queries by Go's resolver", from(aliasName, typeA, typeAAAA, typeCNAME) == "Go", "%s", from(aliasName, typeA, typeAAAA, typeCNAME))
		check("chroot: PTR query by Go's resolver", from(ptrName, typePTR) == "Go", "%s", from(ptrName, typePTR))
	}
	// net uses the Go resolver for these on every Unix system.
	check("chroot: MX, NS, TXT and SRV queries by Go's resolver", from(zone, typeMX, typeNS, typeTXT) == "Go" && from(srvName, typeSRV) == "Go",
		"zone %s, SRV %s", from(zone, typeMX, typeNS, typeTXT), from(srvName, typeSRV))
	check("chroot: no query for a name in the chroot's /etc/hosts", from("filehost.cgonet.test.", typeA, typeAAAA) == "none", "%s", from("filehost.cgonet.test.", typeA, typeAAAA))
}

// chrootChild runs in the child. It changes its root to dir and checks the
// answers of net and os/user there.
func chrootChild(dir string) {
	if err := syscall.Chroot(dir); err != nil {
		check("chroot", false, "%v", err)
		os.Exit(1)
	}
	if err := os.Chdir("/"); err != nil {
		check("chdir /", false, "%v", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := net.DefaultResolver

	addrs, err := r.LookupHost(ctx, "host.cgonet.test")
	slices.Sort(addrs)
	check(`chroot: LookupHost("host.cgonet.test")`, err == nil && slices.Equal(addrs, []string{hostIPv4, hostIPv6}), "%v, err %v", addrs, err)

	addrs, err = r.LookupHost(ctx, "filehost.cgonet.test")
	check(`chroot: LookupHost("filehost.cgonet.test") from /etc/hosts`, err == nil && slices.Equal(addrs, []string{"192.0.2.20"}), "%v, err %v", addrs, err)

	cname, err := r.LookupCNAME(ctx, "alias.cgonet.test")
	check(`chroot: LookupCNAME("alias.cgonet.test")`, err == nil && cname == hostName, "%q, err %v", cname, err)

	names, err := r.LookupAddr(ctx, hostIPv4)
	check(`chroot: LookupAddr("`+hostIPv4+`")`, err == nil && slices.Equal(names, []string{hostName}), "%v, err %v", names, err)

	mx, err := r.LookupMX(ctx, "cgonet.test")
	check(`chroot: LookupMX("cgonet.test")`, err == nil && len(mx) == 1 && mx[0].Host == mxHost && mx[0].Pref == 10, "%v, err %v", mxString(mx), err)

	ns, err := r.LookupNS(ctx, "cgonet.test")
	check(`chroot: LookupNS("cgonet.test")`, err == nil && len(ns) == 1 && ns[0].Host == nsHost, "%d records, err %v", len(ns), err)

	txt, err := r.LookupTXT(ctx, "cgonet.test")
	check(`chroot: LookupTXT("cgonet.test")`, err == nil && slices.Equal(txt, []string{txtText}), "%q, err %v", txt, err)

	_, srv, err := r.LookupSRV(ctx, "x", "tcp", "cgonet.test")
	check(`chroot: LookupSRV("x", "tcp", "cgonet.test")`, err == nil && len(srv) == 1 && srv[0].Target == hostName && srv[0].Port == srvPort, "%d records, err %v", len(srv), err)

	_, err = r.LookupHost(ctx, "missing.cgonet.test")
	var dnsErr *net.DNSError
	check(`chroot: LookupHost("missing.cgonet.test") is not found`, errors.As(err, &dnsErr) && dnsErr.IsNotFound, "err %v", err)

	// os/user with users and groups the system does not have:
	//   - IDs above 1<<31, because uid_t and gid_t are signed on QNX
	//   - entries longer than the buffer sysconf suggests. getpwnam_r and
	//     getgrnam_r return ERANGE, and the lookup retries with a larger
	//     buffer.
	//   - a user in many groups
	u, err := user.Lookup("bignum")
	check(`chroot: user.Lookup("bignum") has uid 4294967294, gid 4294967293`, err == nil && u.Uid == "4294967294" && u.Gid == "4294967293", "%s, err %v", userString(u), err)
	u, err = user.LookupId("4294967294")
	check(`chroot: user.LookupId("4294967294")`, err == nil && u.Username == "bignum" && u.Uid == "4294967294", "%s, err %v", userString(u), err)
	g, err := user.LookupGroupId("4294967293")
	check(`chroot: user.LookupGroupId("4294967293")`, err == nil && g.Name == "bigid" && g.Gid == "4294967293", "%v, err %v", g, err)
	g, err = user.LookupGroup("bigid")
	check(`chroot: user.LookupGroup("bigid")`, err == nil && g.Gid == "4294967293", "%v, err %v", g, err)
	if u, err := user.Lookup("bignum"); err == nil {
		gids, err := u.GroupIds()
		check("chroot: GroupIds of bignum", err == nil && slices.Equal(gids, []string{"4294967293"}), "%v, err %v", gids, err)
	}

	u, err = user.Lookup("longgecos")
	check("chroot: user.Lookup of a user with a 3000-byte gecos field", err == nil && u.Name == strings.Repeat("g", 3000), "name of %d bytes, err %v", len(nameOf(u)), err)
	g, err = user.LookupGroup("biggroup")
	check("chroot: user.LookupGroup of a group whose line has 4200 bytes of members", err == nil && g.Gid == "3000", "%v, err %v", g, err)

	if u, err := user.Lookup("manygroups"); err == nil {
		gids, err := u.GroupIds()
		ok := err == nil && len(gids) == nManyGroups+1 && slices.Contains(gids, "2002") && slices.Contains(gids, "3001") && slices.Contains(gids, fmt.Sprint(3000+nManyGroups))
		check(fmt.Sprintf("chroot: GroupIds of a user in %d groups", nManyGroups+1), ok, "%d groups, err %v", len(gids), err)
	} else {
		check(`chroot: user.Lookup("manygroups")`, false, "err %v", err)
	}

	if failed {
		os.Exit(1)
	}
	os.Exit(0)
}

func mxString(mx []*net.MX) string {
	var s []string
	for _, m := range mx {
		s = append(s, fmt.Sprintf("%s/%d", m.Host, m.Pref))
	}
	return strings.Join(s, " ")
}

func userString(u *user.User) string {
	if u == nil {
		return "no user"
	}
	return fmt.Sprintf("%s uid %s gid %s", u.Username, u.Uid, u.Gid)
}

func nameOf(u *user.User) string {
	if u == nil {
		return ""
	}
	return u.Name
}
