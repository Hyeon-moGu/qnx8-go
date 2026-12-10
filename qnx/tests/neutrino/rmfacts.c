/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * What a resource manager made with the C framework answers, and a client
 * that asks the same of any server. The tests of package resmgr
 * (qnx/neutrino/resmgr) run the client against a Go server and against a
 * C framework server, and compare what it prints.
 *
 * Modes:
 *
 *   rmfacts serve PATH   serves a file at PATH with the defaults that
 *                        iofunc_func_init sets, on the channel that
 *                        dispatch_create makes, until a signal ends it.
 *                        A read returns the priority that the thread
 *                        handling it runs at (sched_curpriority), as text.
 *   rmfacts prio FILE    reads FILE from a thread at priorities 6, 15 and
 *                        30, and prints each answer.
 *   rmfacts calls FILE   calls devctl() with a command of each direction,
 *                        isatty(), fsync(), fdatasync(), fpathconf() and
 *                        pathconf() on FILE, and prints each result.
 *   rmfacts access DIR   opens DIR/x and calls access(), chmod(), chown()
 *                        and utime() on it from processes with other user
 *                        and group IDs. Between the steps, root changes
 *                        the mode and owner of DIR/x, so the server must
 *                        keep chmod and chown.
 *   rmfacts dirops DIR   creates, renames and removes entries of DIR as
 *                        another user, with DIR at mode 0755 and at 0777.
 *                        DIR must hold the file x.
 *   rmfacts dup FILE     sends _IO_DUP for an open of FILE by another
 *                        process. A process of another user and one of
 *                        root forge the message, and dupfd() sends it with
 *                        a handle. Then fork, posix_spawn and the shell's
 *                        cmd < FILE pass the descriptor as usual.
 *
 * Run as root. A C framework server for access and dup is
 * qnx/tests/neutrino/dirfacts.c with -serve PATH -rw. For dirops, the
 * reference is a directory of a QNX file system.
 *
 * Build: qcc -Wall -Wextra -o rmfacts rmfacts.c
 */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <pthread.h>
#include <sched.h>
#include <signal.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <utime.h>
#include <sys/dcmd_all.h>
#include <sys/dispatch.h>
#include <sys/dupfd.h>
#include <sys/iofunc.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/stat.h>
#include <sys/wait.h>

extern char **environ;

static const char *errname(int e) {
	static char b[32];
	switch (e) {
	case EOK: return "ok";
	case EPERM: return "EPERM";
	case ENOENT: return "ENOENT";
	case EINTR: return "EINTR";
	case EIO: return "EIO";
	case EBADF: return "EBADF";
	case EACCES: return "EACCES";
	case EINVAL: return "EINVAL";
	case ENOTTY: return "ENOTTY";
	case ENOSYS: return "ENOSYS";
	case ENOTSUP: return "ENOTSUP";
	case ESPIPE: return "ESPIPE";
	case E2BIG: return "E2BIG";
	case ESRCH: return "ESRCH";
	case EEXIST: return "EEXIST";
	case ENOTDIR: return "ENOTDIR";
	case EISDIR: return "EISDIR";
	case ENOTEMPTY: return "ENOTEMPTY";
	case EXDEV: return "EXDEV";
	}
	snprintf(b, sizeof b, "errno %d", e);
	return b;
}

/* ---- serve: a C framework server with its defaults ---------------------- */

static int s_read(resmgr_context_t *ctp, io_read_t *msg, RESMGR_OCB_T *vocb) {
	iofunc_ocb_t *ocb = vocb;
	int nonblock, r;
	if ((r = iofunc_read_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	if ((msg->i.xtype & _IO_XTYPE_MASK) != _IO_XTYPE_NONE)
		return ENOSYS;
	struct sched_param p;
	SchedGet(0, 0, &p);
	char b[16];
	int n = snprintf(b, sizeof b, "%d\n", p.sched_curpriority);
	int off = ocb->offset < n ? (int)ocb->offset : n;
	int k = n - off < (int)msg->i.nbytes ? n - off : (int)msg->i.nbytes;
	ocb->offset += k;
	MsgReply(ctp->rcvid, k, b + off, (size_t)k);
	return _RESMGR_NOREPLY;
}

static int serve(const char *path) {
	static resmgr_connect_funcs_t cf;
	static resmgr_io_funcs_t iof;
	static iofunc_attr_t attr;
	resmgr_attr_t ra;
	dispatch_t *dpp = dispatch_create();
	if (!dpp) {
		perror("dispatch_create");
		return 1;
	}
	iofunc_func_init(_RESMGR_CONNECT_NFUNCS, &cf, _RESMGR_IO_NFUNCS, &iof);
	iof.read = s_read;
	iofunc_attr_init(&attr, S_IFREG | 0644, NULL, NULL);
	memset(&ra, 0, sizeof ra);
	ra.nparts_max = 1;
	ra.msg_max_size = 2048;
	if (resmgr_attach(dpp, &ra, path, _FTYPE_ANY, 0, &cf, &iof, &attr) == -1) {
		perror("resmgr_attach");
		return 1;
	}
	dispatch_context_t *ctp = dispatch_context_alloc(dpp);
	for (;;) {
		dispatch_context_t *c = dispatch_block(ctp);
		if (c == NULL) {
			if (errno == EINTR)
				continue;
			perror("dispatch_block");
			return 1;
		}
		ctp = c;
		dispatch_handler(ctp);
	}
}

/* ---- prio --------------------------------------------------------------- */

static int prio(const char *file) {
	static const int prios[] = { 6, 15, 30 };
	for (size_t i = 0; i < sizeof prios / sizeof prios[0]; i++) {
		int e = pthread_setschedprio(pthread_self(), prios[i]);
		if (e != EOK) {
			printf("pthread_setschedprio(%d): %s\n", prios[i], errname(e));
			return 1;
		}
		char b[32];
		ssize_t n = -1;
		int fd = open(file, O_RDONLY);
		if (fd != -1) {
			n = read(fd, b, sizeof b - 1);
			e = errno;
			close(fd);
		} else {
			e = errno;
		}
		if (n < 0) {
			printf("client at priority %d: %s\n", prios[i], errname(e));
			continue;
		}
		b[n] = 0;
		b[strcspn(b, "\n")] = 0;
		printf("client at priority %d: the server read at priority %s\n", prios[i], b);
	}
	return 0;
}

/* ---- calls -------------------------------------------------------------- */

/* Commands of class _DCMD_MISC that no QNX driver uses here. A Go test
 * server answers them. */
#define DCMD_TEST_TOFROM __DIOTF(_DCMD_MISC, 0x51, char[16])
#define DCMD_TEST_TO __DIOT(_DCMD_MISC, 0x52, char[16])
#define DCMD_TEST_FROM __DIOF(_DCMD_MISC, 0x53, char[16])
#define DCMD_TEST_NONE __DION(_DCMD_MISC, 0x54)
#define DCMD_TEST_BIG __DIOTF(_DCMD_MISC, 0x55, char[4096])

static void dc(int fd, const char *name, int cmd, const char *in, size_t n) {
	char b[16];
	int info = -1;
	memset(b, 0, sizeof b);
	if (in)
		snprintf(b, sizeof b, "%s", in);
	int e = devctl(fd, cmd, n ? b : NULL, n, &info);
	if (e != EOK) {
		printf("devctl %s (%#x): %s\n", name, (unsigned)cmd, errname(e));
		return;
	}
	printf("devctl %s (%#x): ok, dev_info %d, data \"%.16s\"\n", name, (unsigned)cmd, info, b);
}

/* dcbig sends 4096 bytes, more than a server's receive buffer usually
 * holds, and counts the bytes that come back complemented. */
static void dcbig(int fd) {
	static unsigned char b[4096];
	for (size_t i = 0; i < sizeof b; i++)
		b[i] = (unsigned char)(i % 251);
	int info = -1;
	int e = devctl(fd, DCMD_TEST_BIG, b, sizeof b, &info);
	if (e != EOK) {
		printf("devctl big (%#x): %s\n", (unsigned)DCMD_TEST_BIG, errname(e));
		return;
	}
	size_t good = 0;
	for (size_t i = 0; i < sizeof b; i++)
		good += b[i] == (unsigned char)~(i % 251);
	printf("devctl big (%#x): ok, dev_info %d, %zu of %zu bytes come back complemented\n", (unsigned)DCMD_TEST_BIG, info, good,
		sizeof b);
}

static int calls(const char *file) {
	static const struct {
		int name;
		const char *s;
	} pc[] = {
		{ _PC_LINK_MAX, "_PC_LINK_MAX" },
		{ _PC_MAX_CANON, "_PC_MAX_CANON" },
		{ _PC_MAX_INPUT, "_PC_MAX_INPUT" },
		{ _PC_NAME_MAX, "_PC_NAME_MAX" },
		{ _PC_PATH_MAX, "_PC_PATH_MAX" },
		{ _PC_PIPE_BUF, "_PC_PIPE_BUF" },
		{ _PC_NO_TRUNC, "_PC_NO_TRUNC" },
		{ _PC_VDISABLE, "_PC_VDISABLE" },
		{ _PC_CHOWN_RESTRICTED, "_PC_CHOWN_RESTRICTED" },
		{ _PC_DOS_SHARE, "_PC_DOS_SHARE" },
		{ _PC_IMAGE_VADDR, "_PC_IMAGE_VADDR" },
		{ _PC_ASYNC_IO, "_PC_ASYNC_IO" },
		{ _PC_PRIO_IO, "_PC_PRIO_IO" },
		{ _PC_SYNC_IO, "_PC_SYNC_IO" },
		{ _PC_SOCK_MAXBUF, "_PC_SOCK_MAXBUF" },
		{ _PC_FILESIZEBITS, "_PC_FILESIZEBITS" },
		{ _PC_SYMLINK_MAX, "_PC_SYMLINK_MAX" },
		{ _PC_SYMLOOP_MAX, "_PC_SYMLOOP_MAX" },
		{ _PC_LINK_DIR, "_PC_LINK_DIR" },
		{ _PC_ALLOC_SIZE_MIN, "_PC_ALLOC_SIZE_MIN" },
		{ _PC_REC_INCR_XFER_SIZE, "_PC_REC_INCR_XFER_SIZE" },
		{ _PC_REC_MAX_XFER_SIZE, "_PC_REC_MAX_XFER_SIZE" },
		{ _PC_REC_MIN_XFER_SIZE, "_PC_REC_MIN_XFER_SIZE" },
		{ _PC_REC_XFER_ALIGN, "_PC_REC_XFER_ALIGN" },
		{ _PC_CASE_SENSITIVE, "_PC_CASE_SENSITIVE" },
		{ _PC_CASE_PRESERVING, "_PC_CASE_PRESERVING" },
		{ 1000, "1000, a name that does not exist" },
	};
	int fd = open(file, O_RDWR);
	if (fd == -1)
		fd = open(file, O_RDONLY);
	if (fd == -1) {
		printf("open %s: %s\n", file, errname(errno));
		return 1;
	}
	int fl = 0;
	int e = devctl(fd, DCMD_ALL_GETFLAGS, &fl, sizeof fl, NULL);
	printf("devctl DCMD_ALL_GETFLAGS: %s, access mode %d\n", errname(e), fl & O_ACCMODE);
	dc(fd, "to and from", DCMD_TEST_TOFROM, "ping", 16);
	dc(fd, "to", DCMD_TEST_TO, "ping", 16);
	dc(fd, "from", DCMD_TEST_FROM, NULL, 16);
	dc(fd, "none", DCMD_TEST_NONE, NULL, 0);
	dcbig(fd);
	errno = EOK;
	int t = isatty(fd);
	printf("isatty: %d, %s\n", t, errname(t ? EOK : errno));
	printf("fsync: %s\n", errname(fsync(fd) == -1 ? errno : EOK));
	printf("fdatasync: %s\n", errname(fdatasync(fd) == -1 ? errno : EOK));
	for (size_t i = 0; i < sizeof pc / sizeof pc[0]; i++) {
		errno = EOK;
		long v = fpathconf(fd, pc[i].name);
		printf("fpathconf(%s): %ld, %s\n", pc[i].s, v, errname(v == -1 ? errno : EOK));
	}
	close(fd);
	for (size_t i = 0; i < 2; i++) {
		errno = EOK;
		long v = pathconf(file, pc[i].name);
		printf("pathconf(FILE, %s): %ld, %s\n", pc[i].s, v, errname(v == -1 ? errno : EOK));
	}
	return 0;
}

/* ---- access ------------------------------------------------------------- */

enum op {
	END,
	OPEN_R,
	OPEN_W,
	OPEN_RW,
	ACCESS_F,
	ACCESS_R,
	ACCESS_W,
	ACCESS_X,
	EACCESS_R,
	ACCESS_DIR_X,
	STAT,
	CHMOD_666,
	CHMOD_640,
	CHOWN_1000,
	CHOWN_1002,
	CHOWN_GROUP_1000,
	CHOWN_GROUP_1001,
	CHOWN_GROUP_1002,
	UTIME_NULL,
	UTIME_TIMES,
	CREATE,
	MKDIR,
	RENAME,
	UNLINK_NEW,
	RMDIR,
	UNLINK_X,
};

static const char *opname[] = {
	[OPEN_R] = "open(x, O_RDONLY)",
	[OPEN_W] = "open(x, O_WRONLY)",
	[OPEN_RW] = "open(x, O_RDWR)",
	[ACCESS_F] = "access(x, F_OK)",
	[ACCESS_R] = "access(x, R_OK)",
	[ACCESS_W] = "access(x, W_OK)",
	[ACCESS_X] = "access(x, X_OK)",
	[EACCESS_R] = "eaccess(x, R_OK)",
	[ACCESS_DIR_X] = "access(DIR, X_OK)",
	[STAT] = "stat(x)",
	[CHMOD_666] = "chmod(x, 0666)",
	[CHMOD_640] = "chmod(x, 0640)",
	[CHOWN_1000] = "chown(x, 1000, 1000)",
	[CHOWN_1002] = "chown(x, 1002, -1)",
	[CHOWN_GROUP_1000] = "chown(x, -1, 1000)",
	[CHOWN_GROUP_1001] = "chown(x, -1, 1001)",
	[CHOWN_GROUP_1002] = "chown(x, -1, 1002)",
	[UTIME_NULL] = "utime(x, NULL)",
	[UTIME_TIMES] = "utime(x, times)",
	[CREATE] = "open(new, O_WRONLY|O_CREAT, 0644)",
	[MKDIR] = "mkdir(d, 0755)",
	[RENAME] = "rename(new, new2)",
	[UNLINK_NEW] = "unlink(new2)",
	[RMDIR] = "rmdir(d)",
	[UNLINK_X] = "unlink(x)",
};

static int doop(enum op op, const char *dir, const char *x) {
	char n[512], n2[512], d[512];
	snprintf(n, sizeof n, "%s/new", dir);
	snprintf(n2, sizeof n2, "%s/new2", dir);
	snprintf(d, sizeof d, "%s/d", dir);
	struct stat st;
	struct utimbuf ut = { 1000000000, 1000000000 };
	int fd = -1, r = 0;
	switch (op) {
	case OPEN_R: r = fd = open(x, O_RDONLY); break;
	case OPEN_W: r = fd = open(x, O_WRONLY); break;
	case OPEN_RW: r = fd = open(x, O_RDWR); break;
	case ACCESS_F: r = access(x, F_OK); break;
	case ACCESS_R: r = access(x, R_OK); break;
	case ACCESS_W: r = access(x, W_OK); break;
	case ACCESS_X: r = access(x, X_OK); break;
	case EACCESS_R: r = eaccess(x, R_OK); break;
	case ACCESS_DIR_X: r = access(dir, X_OK); break;
	case STAT: r = stat(x, &st); break;
	case CHMOD_666: r = chmod(x, 0666); break;
	case CHMOD_640: r = chmod(x, 0640); break;
	case CHOWN_1000: r = chown(x, 1000, 1000); break;
	case CHOWN_1002: r = chown(x, 1002, (gid_t)-1); break;
	case CHOWN_GROUP_1000: r = chown(x, (uid_t)-1, 1000); break;
	case CHOWN_GROUP_1001: r = chown(x, (uid_t)-1, 1001); break;
	case CHOWN_GROUP_1002: r = chown(x, (uid_t)-1, 1002); break;
	case UTIME_NULL: r = utime(x, NULL); break;
	case UTIME_TIMES: r = utime(x, &ut); break;
	case CREATE: r = fd = open(n, O_WRONLY | O_CREAT, 0644); break;
	case MKDIR: r = mkdir(d, 0755); break;
	case RENAME: r = rename(n, n2); break;
	case UNLINK_NEW: r = unlink(n2); break;
	case RMDIR: r = rmdir(d); break;
	case UNLINK_X: r = unlink(x); break;
	case END: break;
	}
	int e = r == -1 ? errno : EOK;
	if (fd != -1)
		close(fd);
	return e;
}

/* as runs the operations ops on DIR/x in a child process with real user
 * ID ruid, effective user ID euid, group ID gid and the supplementary
 * group list groups (ngroups entries), and prints each result. */
static void as(const char *dir, int ruid, int euid, int gid, int ngroups, const gid_t *groups, const enum op *ops) {
	char x[512];
	snprintf(x, sizeof x, "%s/x", dir);
	printf("uid %d", euid);
	if (ruid != euid)
		printf(" (real %d)", ruid);
	printf(" gid %d groups", gid);
	for (int i = 0; i < ngroups; i++)
		printf(" %d", (int)groups[i]);
	printf("%s:\n", ngroups ? "" : " none");
	fflush(stdout);
	pid_t pid = fork();
	if (pid == 0) {
		if (setgroups(ngroups, groups) == -1 || setgid((gid_t)gid) == -1 || setreuid((uid_t)ruid, (uid_t)euid) == -1) {
			printf("  cannot take the IDs: %s\n", errname(errno));
			fflush(stdout);
			_exit(1);
		}
		for (; *ops != END; ops++)
			printf("  %s: %s\n", opname[*ops], errname(doop(*ops, dir, x)));
		fflush(stdout);
		_exit(0);
	}
	int status;
	waitpid(pid, &status, 0);
}

/* root changes the mode and owner of DIR/name, or of DIR if name is NULL. */
static void root(const char *dir, const char *name, mode_t mode, int uid, int gid) {
	char x[512];
	snprintf(x, sizeof x, "%s%s%s", dir, name ? "/" : "", name ? name : "");
	int e1 = chmod(x, mode) == -1 ? errno : EOK;
	int e2 = chown(x, (uid_t)uid, (gid_t)gid) == -1 ? errno : EOK;
	name = name ? name : "DIR";
	printf("root: chmod(%s, %#o): %s, chown(%s, %d, %d): %s\n", name, (unsigned)mode, errname(e1), name, uid, gid, errname(e2));
}

static int access_(const char *dir) {
	static const gid_t none[1], g1001[] = { 1001 };
	setvbuf(stdout, NULL, _IOLBF, 0);
	root(dir, "x", 0644, 0, 0);
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ OPEN_R, OPEN_W, OPEN_RW, ACCESS_F, ACCESS_R, ACCESS_W, ACCESS_X, ACCESS_DIR_X, STAT,
		CHMOD_666, CHOWN_1000, CHOWN_GROUP_1001, UTIME_NULL, UTIME_TIMES, END });
	as(dir, 0, 0, 0, 0, none, (const enum op[]){ OPEN_RW, ACCESS_W, ACCESS_X, ACCESS_DIR_X, END });
	root(dir, "x", 0600, 0, 0);
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ OPEN_R, ACCESS_F, ACCESS_R, STAT, END });
	as(dir, 1000, 0, 0, 0, none, (const enum op[]){ ACCESS_R, ACCESS_W, EACCESS_R, OPEN_R, END });
	as(dir, 0, 1000, 1000, 0, none, (const enum op[]){ ACCESS_R, ACCESS_W, EACCESS_R, OPEN_R, END });
	root(dir, "x", 0600, 1000, 0);
	as(dir, 1000, 1000, 1000, 1, g1001, (const enum op[]){ OPEN_RW, ACCESS_W, UTIME_TIMES, UTIME_NULL, CHOWN_1000, CHOWN_GROUP_1001,
		CHOWN_GROUP_1002, CHOWN_1002, CHMOD_640, END });
	root(dir, "x", 0640, 0, 1001);
	as(dir, 1000, 1000, 1001, 0, none, (const enum op[]){ OPEN_R, OPEN_W, UTIME_NULL, END });
	as(dir, 1000, 1000, 1000, 1, g1001, (const enum op[]){ OPEN_R, END });
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ OPEN_R, END });
	root(dir, "x", 0646, 0, 0);
	as(dir, 1002, 1002, 1002, 0, none, (const enum op[]){ OPEN_R, OPEN_W, UTIME_NULL, UTIME_TIMES, END });
	root(dir, "x", 0644, 0, 0);
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ CHOWN_GROUP_1000, END });
	root(dir, "x", 0644, 0, 0);
	return 0;
}

/* dirops creates, renames and removes entries of DIR as another user,
 * first with DIR at mode 0755 and then at 0777, both owned by root. DIR
 * holds the file x. */
static int dirops(const char *dir) {
	static const gid_t none[1];
	setvbuf(stdout, NULL, _IOLBF, 0);
	root(dir, NULL, 0755, 0, 0);
	root(dir, "x", 0644, 0, 0);
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ CREATE, MKDIR, UNLINK_X, END });
	root(dir, NULL, 0777, 0, 0);
	as(dir, 1000, 1000, 1000, 0, none, (const enum op[]){ CREATE, MKDIR, RENAME, UNLINK_NEW, RMDIR, END });
	root(dir, NULL, 0755, 0, 0);
	return 0;
}

/* ---- dup ---------------------------------------------------------------- */

/* forge sends _IO_DUP messages that name the open coid of process victim
 * on the server of file, for every scoid from 0x10000 to 0x100ff, after
 * taking the user ID uid. It prints how many the server accepted and how
 * many it refused with EACCES. The others name no open and get EBADF. */
static void forge(const char *file, int victim, int coid, int uid) {
	if (uid && (setgid((gid_t)uid) == -1 || setuid((uid_t)uid) == -1)) {
		printf("  cannot take the IDs: %s\n", errname(errno));
		return;
	}
	int own = open(file, O_RDONLY);
	struct _server_info si;
	if (own == -1 || ConnectServerInfo(0, own, &si) == -1) {
		printf("  uid %d: cannot find the server of %s: %s\n", uid, file, errname(errno));
		return;
	}
	close(own);
	int accepted = 0, eacces = 0, other = 0, last = 0;
	for (int scoid = 0x10000; scoid < 0x10100; scoid++) {
		int co = ConnectAttach(0, si.pid, si.chid, 0, 0);
		if (co == -1) {
			printf("  ConnectAttach: %s\n", errname(errno));
			return;
		}
		struct _io_dup d;
		memset(&d, 0, sizeof d);
		d.type = _IO_DUP;
		d.combine_len = sizeof d;
		d.info.pid = victim;
		d.info.chid = si.chid;
		d.info.scoid = scoid;
		d.info.coid = coid;
		long st = MsgSend_r(co, &d, sizeof d, NULL, 0);
		if (st == EOK)
			accepted++;
		else if (st == -EACCES)
			eacces++;
		else if (st != -EBADF)
			other++, last = (int)-st;
		close(co);
	}
	printf("  uid %d: _IO_DUP naming the open of root: %d accepted, %d refused with EACCES, %d other errors%s%s\n", uid,
		accepted, eacces, other, other ? ", last " : "", other ? errname(last) : "");
}

static int child(const char *what, void (*fn)(const char *, int, int, int), const char *file, int victim, int fd, int uid) {
	fflush(stdout);
	pid_t pid = fork();
	if (pid == 0) {
		fn(file, victim, fd, uid);
		fflush(stdout);
		_exit(0);
	}
	int status;
	waitpid(pid, &status, 0);
	if (!WIFEXITED(status) || WEXITSTATUS(status) != 0)
		printf("  %s: status %#x\n", what, status);
	return 0;
}

/* receive takes uid 1000, waits for a handle on fd p, and calls dupfd()
 * with it twice. */
static void receive(int p, int q) {
	dupfd_handle_t h;
	char c = 'r';
	if (setgid(1000) == -1 || setuid(1000) == -1)
		printf("  cannot take the IDs: %s\n", errname(errno));
	write(q, &c, 1);
	if (read(p, &h, sizeof h) != sizeof h)
		return;
	int fd = dupfd(h, 0);
	int e = errno;
	char b[64] = "";
	ssize_t n = fd == -1 ? -1 : read(fd, b, sizeof b - 1);
	printf("  uid 1000: dupfd(handle): %s, read: %zd bytes\n", errname(fd == -1 ? e : EOK), n);
	fd = dupfd(h, 0);
	printf("  uid 1000: dupfd of the same handle again: %s\n", errname(fd == -1 ? errno : EOK));
}

/* legit opens file as uid 1000 and passes the descriptor on with fork,
 * posix_spawn and the shell. */
static void legit(const char *file) {
	char cmd[600];
	if (setgid(1000) == -1 || setuid(1000) == -1)
		printf("  cannot take the IDs: %s\n", errname(errno));
	int fd = open(file, O_RDONLY);
	if (fd == -1) {
		printf("  uid 1000: open: %s\n", errname(errno));
		return;
	}
	fflush(stdout);
	pid_t pid = fork();
	if (pid == 0) {
		char b[64];
		ssize_t n = read(fd, b, sizeof b);
		printf("  uid 1000: fork, the child reads the descriptor: %s, %zd bytes\n", errname(n == -1 ? errno : EOK), n);
		fflush(stdout);
		_exit(0);
	}
	int status;
	waitpid(pid, &status, 0);
	lseek(fd, 0, SEEK_SET);
	if (fd != 3 && (dup2(fd, 3) == -1 || close(fd) == -1))
		printf("  dup2: %s\n", errname(errno));
	char *argv[] = { "sh", "-c", "cat <&3 | wc -c | tr -d ' '", NULL };
	fflush(stdout);
	int e = posix_spawnp(&pid, "sh", NULL, NULL, argv, environ);
	printf("  uid 1000: posix_spawn of sh with the descriptor: %s, sh reads: ", errname(e));
	fflush(stdout);
	if (e == EOK)
		waitpid(pid, &status, 0);
	close(3);
	snprintf(cmd, sizeof cmd, "cat < %s | wc -c | tr -d ' '", file);
	printf("  uid 1000: sh -c 'cat < FILE': ");
	fflush(stdout);
	e = system(cmd);
	if (e != 0)
		printf("  status %#x\n", e);
}

static void forge1000(const char *file, int victim, int fd, int uid) {
	(void)uid;
	forge(file, victim, fd, 1000);
}
static void forge0(const char *file, int victim, int fd, int uid) {
	(void)uid;
	forge(file, victim, fd, 0);
}
static void legit1000(const char *file, int victim, int fd, int uid) {
	(void)victim, (void)fd, (void)uid;
	legit(file);
}

static int dup_(const char *file) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	int fd = open(file, O_RDWR);
	if (fd == -1) {
		printf("root: open(FILE, O_RDWR): %s\n", errname(errno));
		return 1;
	}
	printf("root: open(FILE, O_RDWR): ok\n");
	child("forge", forge1000, file, getpid(), fd, 1000);
	child("forge", forge0, file, getpid(), fd, 0);

	int p[2], q[2];
	if (pipe(p) == -1 || pipe(q) == -1)
		return 1;
	fflush(stdout);
	pid_t pid = fork();
	if (pid == 0) {
		close(fd);
		receive(p[0], q[1]);
		fflush(stdout);
		_exit(0);
	}
	char c;
	read(q[0], &c, 1);
	dupfd_handle_t h = 0;
	int r = dupfd_register(pid, fd, 0, &h);
	printf("root: dupfd_register(child, fd): %s\n", errname(r == -1 ? errno : EOK));
	write(p[1], &h, sizeof h);
	int status;
	waitpid(pid, &status, 0);
	close(fd);
	child("legit", legit1000, file, 0, 0, 1000);
	return 0;
}

int main(int argc, char **argv) {
	if (argc == 3 && strcmp(argv[1], "serve") == 0)
		return serve(argv[2]);
	if (argc == 3 && strcmp(argv[1], "prio") == 0)
		return prio(argv[2]);
	if (argc == 3 && strcmp(argv[1], "calls") == 0)
		return calls(argv[2]);
	if (argc == 3 && strcmp(argv[1], "access") == 0)
		return access_(argv[2]);
	if (argc == 3 && strcmp(argv[1], "dirops") == 0)
		return dirops(argv[2]);
	if (argc == 3 && strcmp(argv[1], "dup") == 0)
		return dup_(argv[2]);
	fprintf(stderr, "usage: rmfacts serve PATH | prio FILE | calls FILE | access DIR | dirops DIR | dup FILE\n");
	return 2;
}
