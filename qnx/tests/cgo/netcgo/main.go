// Command netcgo checks packages net and os/user built with cgo on QNX.
// Built with -tags netcgo, net resolves names with the C library's
// getaddrinfo, getnameinfo and res_nsearch (in libsocket). os/user looks
// users and groups up with getpwuid_r, getpwnam_r, getgrgid_r, getgrnam_r
// and getgrouplist. The program compares their answers with the same C
// functions called directly.
//
// Then, run as root, it serves a test zone on 127.0.0.1 port 53 and runs
// itself again in a chroot (see chroot.go). The /etc/resolv.conf of the
// chroot names that server. Its /etc/passwd and /etc/group hold users and
// groups made for the checks. The server tells from each query which
// resolver sent it. No query leaves the target. Without root or with port
// 53 in use, these checks print a "not run" line instead.
//
// Built without -tags netcgo, the program expects net to use the Go
// resolver for every lookup, which is the default on QNX. It prints one
// line per check and exits with status 1 if any check failed. Run it with
// GODEBUG=netdns=2 to see the resolver that net chose.
package main

/*
#cgo LDFLAGS: -lsocket
#include <arpa/inet.h>
#include <netdb.h>
#include <netinet/in.h>
#include <pwd.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

// lookup writes the addresses getaddrinfo finds for host to out, each
// followed by a space, and returns getaddrinfo's result.
static int lookup(const char *host, char *out, int outlen) {
	struct addrinfo hints, *res, *ai;
	char buf[INET6_ADDRSTRLEN];
	int e;

	memset(&hints, 0, sizeof hints);
	hints.ai_socktype = SOCK_STREAM;
	e = getaddrinfo(host, NULL, &hints, &res);
	if (e != 0)
		return e;
	out[0] = 0;
	for (ai = res; ai != NULL; ai = ai->ai_next) {
		const void *a;
		if (ai->ai_family == AF_INET)
			a = &((struct sockaddr_in *)ai->ai_addr)->sin_addr;
		else if (ai->ai_family == AF_INET6)
			a = &((struct sockaddr_in6 *)ai->ai_addr)->sin6_addr;
		else
			continue;
		if (inet_ntop(ai->ai_family, a, buf, sizeof buf) != NULL && strlen(out) + strlen(buf) + 2 < (size_t)outlen) {
			strcat(out, buf);
			strcat(out, " ");
		}
	}
	freeaddrinfo(res);
	return 0;
}

static char *pw_name(struct passwd *p) { return p->pw_name; }
static char *pw_dir(struct passwd *p) { return p->pw_dir; }
*/
import "C"

import (
	"fmt"
	"net"
	"os"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unsafe"
)

var failed bool

func check(what string, ok bool, format string, args ...any) {
	status := "ok"
	if !ok {
		status = "FAIL"
		failed = true
	}
	fmt.Printf("%s: %s: %s\n", status, what, fmt.Sprintf(format, args...))
}

// notRun prints a line for checks that could not run. Such a line is
// neither a pass nor a failure.
func notRun(what, why string) {
	fmt.Printf("not run: %s: %s\n", what, why)
}

func main() {
	if dir := os.Getenv(chrootEnv); dir != "" {
		chrootChild(dir)
		return
	}
	fmt.Printf("netcgo: %s/%s %s, netcgo tag %v\n", runtime.GOOS, runtime.GOARCH, runtime.Version(), netcgoTag)

	addrs, err := net.LookupHost("localhost")
	addrs = slices.Compact(slices.Sorted(slices.Values(addrs)))
	host := C.CString("localhost")
	buf := (*C.char)(C.malloc(1024))
	e := C.lookup(host, buf, 1024)
	caddrs := slices.Compact(slices.Sorted(slices.Values(strings.Fields(C.GoString(buf)))))
	C.free(unsafe.Pointer(buf))
	C.free(unsafe.Pointer(host))
	check(`net.LookupHost("localhost")`, err == nil && slices.Contains(addrs, "127.0.0.1"), "%v, err %v", addrs, err)
	check("net and getaddrinfo called from C give the same addresses", e == 0 && slices.Equal(addrs, caddrs), "net %v, C %v (getaddrinfo %d)", addrs, caddrs, e)

	names, err := net.LookupAddr("127.0.0.1")
	ok := err == nil && len(names) > 0 && strings.HasPrefix(names[0], "localhost")
	check(`net.LookupAddr("127.0.0.1")`, ok, "%v, err %v", names, err)

	u, err := user.Current()
	pw := C.getpwuid(C.getuid())
	if err != nil || pw == nil {
		check("user.Current", false, "err %v, getpwuid %v", err, pw)
		os.Exit(1)
	}
	check("user.Current is getpwuid(getuid())", u.Uid == strconv.Itoa(os.Getuid()) && u.Username == C.GoString(C.pw_name(pw)) && u.HomeDir == C.GoString(C.pw_dir(pw)),
		"uid %s, name %s, home %s", u.Uid, u.Username, u.HomeDir)

	byName, err := user.Lookup(u.Username)
	check("user.Lookup", err == nil && byName.Uid == u.Uid, "%s: uid %s, err %v", u.Username, uidOf(byName), err)

	g, err := user.LookupGroupId(u.Gid)
	check("user.LookupGroupId", err == nil && g.Gid == u.Gid, "gid %s: %v, err %v", u.Gid, g, err)

	gids, err := u.GroupIds()
	check("User.GroupIds (getgrouplist)", err == nil && slices.Contains(gids, u.Gid), "%v, err %v", gids, err)

	// QNX's getpwnam_r, getpwuid_r, getgrnam_r and getgrgid_r return 0
	// and a nil result for an entry that does not exist.
	_, err = user.Lookup("qnx8go-no-such-user")
	_, isUnknown := err.(user.UnknownUserError)
	check("user.Lookup of a missing user", isUnknown, "err %v", err)
	_, err = user.LookupId("123456")
	_, isUnknown = err.(user.UnknownUserIdError)
	check("user.LookupId of a missing uid", isUnknown, "err %v", err)
	_, err = user.LookupGroup("qnx8go-no-such-group")
	_, isUnknown = err.(user.UnknownGroupError)
	check("user.LookupGroup of a missing group", isUnknown, "err %v", err)
	_, err = user.LookupGroupId("123456")
	_, isUnknown = err.(user.UnknownGroupIdError)
	check("user.LookupGroupId of a missing gid", isUnknown, "err %v", err)

	chrootChecks()

	if failed {
		os.Exit(1)
	}
}

func uidOf(u *user.User) string {
	if u == nil {
		return ""
	}
	return u.Uid
}
