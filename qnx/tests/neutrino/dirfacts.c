/*
 * Copyright 2026 The qnx8-go Authors. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 *
 * What QNX 8.0's own programs send to a directory served by a resource
 * manager, and what the C resource-manager framework answers. Package
 * resmgr (qnx/neutrino/resmgr) implements directories against what this
 * program shows.
 *
 * The C server here is built with the framework as a C resource manager
 * normally is. Among other functions, it uses:
 *
 *   - resmgr_attach with _RESMGR_FLAG_DIR
 *   - iofunc_func_init and iofunc_attr_init
 *   - iofunc_open_default and iofunc_stat_default
 *
 * It serves a fixed tree:
 *
 *   DIR/          directory 0755
 *   DIR/x         file 0644, "hello\n"
 *   DIR/sub/      directory 0755
 *   DIR/sub/y     file 0644, "nested\n"
 *
 * Its open handler resolves the path below DIR to a node. Its read
 * handler returns file contents. For a directory read with
 * _IO_XTYPE_READDIR, it returns struct dirent records in the form a qnx6
 * file system returns them:
 *
 *   - "." and ".." come first.
 *   - Each record is 8-byte aligned.
 *   - d_offset is the position of the next entry.
 *
 * Every other request goes to the framework's defaults. Every message is
 * logged as it is received, before the framework handles it.
 *
 * Modes:
 *
 *   dirfacts              serves DIR at /dev/nto2-dirfacts-PID in a thread
 *                         and runs the tools and C calls listed below
 *                         against it. It prints the messages each one sent
 *                         and what it got. It then makes the same C calls
 *                         against QNX's own servers.
 *   dirfacts -serve PATH [-rw]
 *                         serves the tree at PATH until SIGTERM or SIGINT
 *                         and logs every message. With -rw it also creates
 *                         files (open with O_CREAT), writes them and
 *                         unlinks them, as a C server that allows that
 *                         does. The defaults answer ENOSYS.
 *   dirfacts -raw PATH    prints the directory records of PATH as
 *                         _readx(_IO_XTYPE_READDIR) returns them, byte for
 *                         byte. It then prints the stat of PATH and of
 *                         every entry.
 *
 * The first mode runs these against DIR:
 *
 *   - shell tools: ls cat cd find stat echo rm mkdir rmdir mv touch
 *   - C calls such as opendir, readdir, rewinddir and unlink
 *
 * Run as root, because resmgr_attach needs it.
 *
 * Build: qcc -Wall -Wextra -o dirfacts dirfacts.c
 */
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <utime.h>
#include <dirent.h>
#include <sys/dispatch.h>
#include <sys/iofunc.h>
#include <sys/iomsg.h>
#include <sys/neutrino.h>
#include <sys/stat.h>

/* ---- the C server ------------------------------------------------------- */

struct node {
	iofunc_attr_t attr; /* first, so that the framework's attr is the node */
	char name[64];
	char *data; /* a file's contents, len bytes */
	size_t len;
	struct node *parent;
	struct node *kids[8];
	int nkids;
};

static struct node root, nx, nsub, ny;
static struct node pool[32]; /* the nodes -rw creates */
static int npool;
static resmgr_connect_funcs_t cfuncs, cdefault;
static resmgr_io_funcs_t iofuncs, iodefault;
static int quiet; /* do not log messages */
static int rw;    /* -serve -rw: create, write and unlink files, as a C server would */
static pthread_mutex_t logmu = PTHREAD_MUTEX_INITIALIZER;

static void logf_(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
static void logf_(const char *fmt, ...) {
	va_list ap;
	if (quiet)
		return;
	pthread_mutex_lock(&logmu);
	va_start(ap, fmt);
	vprintf(fmt, ap);
	va_end(ap);
	pthread_mutex_unlock(&logmu);
}

static const char *subname(int s) {
	static const char *n[] = { "combine", "combine_close", "open", "unlink", "rename", "mknod", "readlink", "link", "rsvd_unblock", "mount" };
	return s >= 0 && s < (int)(sizeof n / sizeof n[0]) ? n[s] : "?";
}

static const char *typename_(unsigned t) {
	switch (t) {
	case _IO_CONNECT: return "connect";
	case _IO_READ: return "read";
	case _IO_WRITE: return "write";
	case _IO_STAT: return "stat";
	case _IO_NOTIFY: return "notify";
	case _IO_DEVCTL: return "devctl";
	case _IO_PATHCONF: return "pathconf";
	case _IO_LSEEK: return "lseek";
	case _IO_CHMOD: return "chmod";
	case _IO_CHOWN: return "chown";
	case _IO_UTIME: return "utime";
	case _IO_OPENFD: return "openfd";
	case _IO_FDINFO: return "fdinfo";
	case _IO_LOCK: return "lock";
	case _IO_SPACE: return "space";
	case _IO_MMAP: return "mmap";
	case _IO_MSG: return "msg";
	case _IO_DUP: return "dup";
	case _IO_CLOSE: return "close";
	case _IO_SYNC: return "sync";
	case _IO_UTIME64: return "utime64";
	}
	return "other";
}

/* describe writes a one-line description of an I/O message (not a connect)
 * of type t at m into b. */
static void describe(char *b, size_t n, unsigned t, const char *m, size_t len) {
	const struct _io_read *r = (const void *)m;
	const struct _io_lseek *l = (const void *)m;
	const struct _io_devctl *d = (const void *)m;
	const struct _io_stat *s = (const void *)m;
	const struct _io_notify *no = (const void *)m;
	switch (t) {
	case _IO_READ:
	case _IO_WRITE:
		if (len >= sizeof *r) {
			unsigned x = r->xtype;
			snprintf(b, n, "%s nbytes=%u xtype=%u%s flags=%#x", typename_(t), r->nbytes, x & _IO_XTYPE_MASK,
				(x & _IO_XTYPE_MASK) == _IO_XTYPE_READDIR ? " (readdir)" : "", x & ~(unsigned)_IO_XTYPE_MASK);
			return;
		}
		break;
	case _IO_LSEEK:
		if (len >= sizeof *l) {
			snprintf(b, n, "lseek whence=%d offset=%lld", l->whence, (long long)l->offset);
			return;
		}
		break;
	case _IO_DEVCTL:
		if (len >= sizeof *d) {
			snprintf(b, n, "devctl dcmd=%#x", (unsigned)d->dcmd);
			return;
		}
		break;
	case _IO_STAT:
		if (len >= sizeof *s) {
			snprintf(b, n, "stat format=%u", s->format);
			return;
		}
		break;
	case _IO_NOTIFY:
		if (len >= offsetof(struct _io_notify, event)) {
			snprintf(b, n, "notify action=%d flags=%#x", no->action, (unsigned)no->flags);
			return;
		}
		break;
	}
	snprintf(b, n, "%s (type %#x)", typename_(t), t);
}

/* logrx logs a received message or pulse. */
static void logrx(resmgr_context_t *ctp) {
	char b[512];
	const char *m = (const char *)ctp->msg;
	size_t len = (size_t)ctp->info.msglen;
	if (ctp->rcvid == 0) {
		const struct _pulse *p = (const void *)m;
		logf_("  rx pulse code=%d\n", p->code);
		return;
	}
	unsigned t = *(const uint16_t *)m;
	if (t != _IO_CONNECT) {
		describe(b, sizeof b, t, m, len);
		logf_("  rx %s (msglen %zd, srcmsglen %zd, reply buffer %zd)\n", b, (ssize_t)ctp->info.msglen,
			(ssize_t)ctp->info.srcmsglen, (ssize_t)ctp->info.dstmsglen);
		return;
	}
	const struct _io_connect *c = (const void *)m;
	size_t hdr = offsetof(struct _io_connect, path);
	char extra[320] = "";
	if (c->extra_len > 0) {
		size_t at = (hdr + c->path_len + 7) & ~(size_t)7;
		/* for rename and link the extra is the other path, NUL-terminated */
		if (c->extra_type == _IO_CONNECT_EXTRA_RENAME || c->extra_type == _IO_CONNECT_EXTRA_LINK ||
		    c->extra_type == _IO_CONNECT_EXTRA_SYMLINK) {
			snprintf(extra, sizeof extra, " extra=\"%.*s\" at offset %zu", (int)(len > at ? strnlen(m + at, len - at) : 0), m + at, at);
		} else if (at + 2 <= len) {
			char d[200];
			describe(d, sizeof d, *(const uint16_t *)(m + at), m + at, len - at);
			snprintf(extra, sizeof extra, " + %s at offset %zu", d, at);
		}
	}
	logf_("  rx connect %s path=\"%.*s\" ioflag=%#x mode=%#o eflag=%#x file_type=%u extra_type=%u extra_len=%u handle=%u%s (msglen %zd, reply buffer %zd)\n",
		subname(c->subtype), (int)strnlen(c->path, c->path_len), c->path, c->ioflag, c->mode, c->eflag,
		c->file_type, c->extra_type, c->extra_len, c->handle, extra, (ssize_t)ctp->info.msglen, (ssize_t)ctp->info.dstmsglen);
}

static void logret(const char *what, int r) {
	if (r == _RESMGR_NOREPLY)
		logf_("     %s: replied\n", what);
	else if (r == _RESMGR_DEFAULT)
		logf_("     %s: framework default\n", what);
	else if (r >= 0)
		logf_("     %s: %s\n", what, r == EOK ? "EOK" : strerror(r));
}

/* lookup resolves a path relative to the root. */
static struct node *lookup(const char *path, int *err) {
	struct node *n = &root;
	const char *p = path;
	*err = 0;
	while (*p) {
		const char *e = strchr(p, '/');
		size_t l = e ? (size_t)(e - p) : strlen(p);
		if (l == 0 || (l == 1 && p[0] == '.')) {
			/* "a//b", "./" */
		} else if (!S_ISDIR(n->attr.mode)) {
			*err = ENOTDIR;
			return NULL;
		} else {
			struct node *k = NULL;
			for (int i = 0; i < n->nkids; i++)
				if (strlen(n->kids[i]->name) == l && memcmp(n->kids[i]->name, p, l) == 0)
					k = n->kids[i];
			if (!k) {
				*err = ENOENT;
				return NULL;
			}
			n = k;
		}
		p += l;
		if (*p == '/')
			p++;
	}
	return n;
}

static void mknode(struct node *n, struct node *parent, const char *name, mode_t mode, const char *data, ino_t ino);

/* parent finds the directory of path and the last component's name. */
static struct node *parent(const char *path, const char **name, int *err) {
	char dir[256];
	const char *slash = strrchr(path, '/');
	*name = slash ? slash + 1 : path;
	snprintf(dir, sizeof dir, "%.*s", slash ? (int)(slash - path) : 0, path);
	struct node *d = lookup(dir, err);
	if (d && !S_ISDIR(d->attr.mode)) {
		*err = ENOTDIR;
		return NULL;
	}
	return d;
}

static int c_open(resmgr_context_t *ctp, io_open_t *msg, RESMGR_HANDLE_T *handle, void *extra) {
	int err;
	(void)handle;
	struct node *n = lookup(msg->connect.path, &err);
	if (!n && err == ENOENT && rw && (msg->connect.ioflag & O_CREAT)) {
		/* create the file, as a C server that allows it does */
		const char *name;
		struct node *d = parent(msg->connect.path, &name, &err);
		if (d && (npool == (int)(sizeof pool / sizeof pool[0]) || d->nkids == (int)(sizeof d->kids / sizeof d->kids[0])))
			d = NULL, err = ENOSPC;
		if (d) {
			n = &pool[npool++];
			mknode(n, d, name, S_IFREG | (msg->connect.mode & 07777), "", (ino_t)(100 + npool));
		}
	}
	int r = n ? iofunc_open_default(ctp, msg, &n->attr, extra) : err;
	if (r == EOK && n && S_ISREG(n->attr.mode) && (msg->connect.ioflag & O_TRUNC) && (msg->connect.ioflag & _IO_FLAG_WR)) {
		n->len = 0;
		n->attr.nbytes = 0;
	}
	logret("open", r);
	return r;
}

/* The other connect functions log the result of the framework's default,
 * which iofunc_func_init set. Where it set none, they return ENOSYS. */
#define CWRAP(fn, mt, xt)                                                                 \
	static int c_##fn(resmgr_context_t *ctp, mt *msg, RESMGR_HANDLE_T *handle, xt *x) { \
		int r = cdefault.fn ? cdefault.fn(ctp, msg, handle, x) : ENOSYS;                \
		logret(#fn, r);                                                                 \
		return r;                                                                       \
	}
CWRAP(rename, io_rename_t, io_rename_extra_t)

/* c_unlink calls the framework's default, or returns ENOSYS where there is
 * none. With -rw it removes the file instead. */
static int c_unlink(resmgr_context_t *ctp, io_unlink_t *msg, RESMGR_HANDLE_T *handle, void *x) {
	int r;
	if (!rw) {
		r = cdefault.unlink ? cdefault.unlink(ctp, msg, handle, x) : ENOSYS;
	} else {
		int err;
		const char *name;
		struct node *d = parent(msg->connect.path, &name, &err);
		struct node *n = lookup(msg->connect.path, &err);
		r = err;
		if (d && n && n != &root) {
			r = S_ISDIR(n->attr.mode) ? EPERM : EOK;
			for (int i = 0; r == EOK && i < d->nkids; i++)
				if (d->kids[i] == n)
					d->kids[i] = d->kids[--d->nkids];
		}
	}
	logret("unlink", r);
	return r;
}
CWRAP(mknod, io_mknod_t, void)
CWRAP(readlink, io_readlink_t, void)
CWRAP(link, io_link_t, io_link_extra_t)

static int dirent_fill(char *b, size_t room, uint64_t ino, off_t next, const char *name) {
	size_t nl = strlen(name);
	size_t rec = (offsetof(struct dirent, d_name) + nl + 1 + 7) & ~(size_t)7;
	if (rec > room)
		return 0;
	struct dirent *d = (struct dirent *)b;
	memset(b, 0, rec);
	d->d_ino = ino;
	d->d_offset = next;
	d->d_reclen = (int16_t)rec;
	d->d_namelen = (int16_t)nl;
	memcpy(d->d_name, name, nl);
	return (int)rec;
}

static int c_read(resmgr_context_t *ctp, io_read_t *msg, RESMGR_OCB_T *vocb) {
	iofunc_ocb_t *ocb = vocb;
	int nonblock, r;
	if ((r = iofunc_read_verify(ctp, msg, ocb, &nonblock)) != EOK) {
		logret("read", r);
		return r;
	}
	struct node *n = (struct node *)ocb->attr;
	unsigned xtype = msg->i.xtype & _IO_XTYPE_MASK;
	if (S_ISDIR(n->attr.mode)) {
		if (xtype != _IO_XTYPE_READDIR) {
			logret("read", EISDIR);
			return EISDIR;
		}
		/* Entry 0 is ".", entry 1 is ".." and the children follow. The
		 * offset is the index of the next entry. */
		static char out[4096];
		size_t room = msg->i.nbytes < sizeof out ? msg->i.nbytes : sizeof out, used = 0;
		for (;;) {
			off_t i = ocb->offset;
			int k;
			if (i == 0)
				k = dirent_fill(out + used, room - used, n->attr.inode, 1, ".");
			else if (i == 1)
				k = dirent_fill(out + used, room - used, n->parent ? n->parent->attr.inode : n->attr.inode, 2, "..");
			else if (i - 2 < n->nkids)
				k = dirent_fill(out + used, room - used, n->kids[i - 2]->attr.inode, i + 1, n->kids[i - 2]->name);
			else
				break;
			if (k == 0)
				break;
			used += (size_t)k;
			ocb->offset++;
		}
		MsgReply(ctp->rcvid, (long)used, out, used);
		logf_("     read: %zu bytes of directory entries\n", used);
		return _RESMGR_NOREPLY;
	}
	if (xtype != _IO_XTYPE_NONE) {
		logret("read", ENOSYS);
		return ENOSYS;
	}
	size_t len = n->len;
	size_t off = ocb->offset < (off_t)len ? (size_t)ocb->offset : len;
	size_t k = len - off < msg->i.nbytes ? len - off : msg->i.nbytes;
	ocb->offset += (off_t)k;
	MsgReply(ctp->rcvid, (long)k, n->data + off, k);
	logf_("     read: %zu bytes\n", k);
	return _RESMGR_NOREPLY;
}

/* The other I/O functions log the result of the framework's default. */
#define IOWRAP(fn, mt)                                                        \
	static int io_##fn(resmgr_context_t *ctp, mt *msg, RESMGR_OCB_T *ocb) { \
		int r = iodefault.fn ? iodefault.fn(ctp, msg, ocb) : ENOSYS;        \
		logret(#fn, r);                                                     \
		return r;                                                           \
	}
IOWRAP(stat, io_stat_t)

/* io_write calls the framework's default. With -rw it writes the contents
 * of a regular file at the offset instead. */
static int io_write(resmgr_context_t *ctp, io_write_t *msg, RESMGR_OCB_T *vocb) {
	iofunc_ocb_t *ocb = vocb;
	int nonblock, r;
	struct node *n = (struct node *)ocb->attr;
	if (!rw || !S_ISREG(n->attr.mode)) {
		r = iodefault.write ? iodefault.write(ctp, msg, ocb) : ENOSYS;
		logret("write", r);
		return r;
	}
	if ((r = iofunc_write_verify(ctp, msg, ocb, &nonblock)) != EOK)
		return r;
	size_t k = msg->i.nbytes, off = (size_t)ocb->offset;
	if (off + k > n->len) {
		char *b = realloc(n->data, off + k);
		if (!b)
			return ENOSPC;
		memset(b + n->len, 0, off + k - n->len);
		n->data = b;
		n->len = off + k;
	}
	resmgr_msgread(ctp, n->data + off, k, sizeof msg->i);
	ocb->offset += (off_t)k;
	n->attr.nbytes = (off_t)n->len;
	n->attr.flags |= IOFUNC_ATTR_MTIME | IOFUNC_ATTR_CTIME | IOFUNC_ATTR_DIRTY_TIME;
	_IO_SET_WRITE_NBYTES(ctp, k);
	logf_("     write: %zu bytes\n", k);
	return EOK;
}
IOWRAP(notify, io_notify_t)
IOWRAP(devctl, io_devctl_t)
IOWRAP(pathconf, io_pathconf_t)
IOWRAP(lseek, io_lseek_t)
IOWRAP(chmod, io_chmod_t)
IOWRAP(chown, io_chown_t)
IOWRAP(utime, io_utime_t)
IOWRAP(openfd, io_openfd_t)
IOWRAP(fdinfo, io_fdinfo_t)
IOWRAP(space, io_space_t)
IOWRAP(sync, io_sync_t)
IOWRAP(utime64, io_utime_t)

static void mknode(struct node *n, struct node *parent, const char *name, mode_t mode, const char *data, ino_t ino) {
	iofunc_attr_init(&n->attr, mode, parent ? &parent->attr : NULL, NULL);
	snprintf(n->name, sizeof n->name, "%s", name);
	n->len = data ? strlen(data) : 0;
	n->data = n->len ? strdup(data) : NULL;
	n->parent = parent;
	n->nkids = 0;
	if (parent)
		parent->kids[parent->nkids++] = n;
	n->attr.nbytes = (off_t)n->len;
	n->attr.inode = ino;
}

static dispatch_t *dpp;
static int link_id = -1;

/* attach registers the tree at path. */
static int attach(const char *path) {
	resmgr_attr_t ra;
	mknode(&root, NULL, "", S_IFDIR | 0755, NULL, 1);
	mknode(&nx, &root, "x", S_IFREG | 0644, "hello\n", 2);
	mknode(&nsub, &root, "sub", S_IFDIR | 0755, NULL, 3);
	mknode(&ny, &nsub, "y", S_IFREG | 0644, "nested\n", 4);
	/* nlink as a file system sets it, which is 2 for a directory plus one
	 * for each subdirectory */
	root.attr.nlink = 3;
	nsub.attr.nlink = 2;
	iofunc_func_init(_RESMGR_CONNECT_NFUNCS, &cfuncs, _RESMGR_IO_NFUNCS, &iofuncs);
	cdefault = cfuncs;
	iodefault = iofuncs;
	cfuncs.open = c_open;
	cfuncs.unlink = c_unlink;
	cfuncs.rename = c_rename;
	cfuncs.mknod = c_mknod;
	cfuncs.readlink = c_readlink;
	cfuncs.link = c_link;
	iofuncs.read = c_read;
	iofuncs.write = io_write;
	iofuncs.stat = io_stat;
	iofuncs.notify = io_notify;
	iofuncs.devctl = io_devctl;
	iofuncs.pathconf = io_pathconf;
	iofuncs.lseek = io_lseek;
	iofuncs.chmod = io_chmod;
	iofuncs.chown = io_chown;
	iofuncs.utime = io_utime;
	iofuncs.openfd = io_openfd;
	iofuncs.fdinfo = io_fdinfo;
	iofuncs.space = io_space;
	iofuncs.sync = io_sync;
	iofuncs.utime64 = io_utime64;
	if (!(dpp = dispatch_create()))
		return -1;
	memset(&ra, 0, sizeof ra);
	ra.nparts_max = 1;
	ra.msg_max_size = 2048;
	link_id = resmgr_attach(dpp, &ra, path, _FTYPE_ANY, _RESMGR_FLAG_DIR | _RESMGR_FLAG_SELF, &cfuncs, &iofuncs, &root.attr);
	return link_id == -1 ? -1 : 0;
}

static void *serve(void *arg) {
	(void)arg;
	dispatch_context_t *ctp = dispatch_context_alloc(dpp);
	for (;;) {
		dispatch_context_t *c = dispatch_block(ctp);
		if (c == NULL) {
			if (errno == EINTR)
				continue;
			break;
		}
		ctp = c;
		logrx(&ctp->resmgr_context);
		dispatch_handler(ctp);
	}
	return NULL;
}

/* ---- -raw: what a directory read returns -------------------------------- */

static void printstat(const char *what, const char *path) {
	struct stat st;
	if (lstat(path, &st) == -1) {
		printf("%s: lstat: %s\n", what, strerror(errno));
		return;
	}
	/* The fields after the "|" differ between servers by design. They are
	 * the block sizes and the device and inode numbers. */
	printf("%s: mode %#o nlink %u size %lld uid %d gid %d | blksize %u blocksize %u nblocks %d blocks %llu rdev %#x ino %llu dev %#x\n",
		what, (unsigned)st.st_mode, (unsigned)st.st_nlink, (long long)st.st_size, (int)st.st_uid, (int)st.st_gid,
		(unsigned)st.st_blksize, (unsigned)st.st_blocksize, (int)st.st_nblocks, (unsigned long long)st.st_blocks,
		(unsigned)st.st_rdev, (unsigned long long)st.st_ino, (unsigned)st.st_dev);
}

static int raw(const char *path) {
	char buf[4096], sub[1024];
	int fd = open(path, O_RDONLY);
	if (fd == -1) {
		printf("open %s: %s\n", path, strerror(errno));
		return 1;
	}
	int records = 0;
	for (int round = 0; round < 2; round++) {
		/* read with a buffer for at most two short records, so that the
		 * server must continue where it stopped */
		for (;;) {
			ssize_t n = _readx(fd, buf, round == 0 ? 48 : sizeof buf, _IO_XTYPE_READDIR, NULL, 0);
			if (n <= 0) {
				printf("readdir (%s): %zd%s%s\n", round == 0 ? "48-byte reads" : "after lseek 0", n, n < 0 ? " " : "", n < 0 ? strerror(errno) : " (end)");
				break;
			}
			for (ssize_t off = 0; off < n;) {
				struct dirent *d = (struct dirent *)(buf + off);
				if (d->d_reclen <= 0 || off + d->d_reclen > n) {
					printf("bad record at %zd\n", off);
					break;
				}
				printf("record reclen %d namelen %d offset %lld name \"%.*s\" bytes 16-:", d->d_reclen, d->d_namelen,
					(long long)d->d_offset, d->d_namelen, d->d_name);
				/* d_ino (bytes 0-7) is a number each server chooses. The
				 * rest is compared byte for byte. */
				for (int i = 16; i < 20 + d->d_namelen + 1; i++)
					printf(" %02x", (unsigned char)buf[off + i]);
				printf("\n");
				if (round == 0) {
					records++;
					if (strcmp(d->d_name, ".") && strcmp(d->d_name, "..")) {
						snprintf(sub, sizeof sub, "%s/%.*s", path, d->d_namelen, d->d_name);
						struct stat st;
						if (lstat(sub, &st) == 0 && st.st_ino != d->d_ino)
							printf("  d_ino %llu != st_ino %llu\n", (unsigned long long)d->d_ino, (unsigned long long)st.st_ino);
					}
				}
				off += d->d_reclen;
			}
		}
		if (round == 0)
			printf("lseek(0, SEEK_SET) -> %lld\n", (long long)lseek(fd, 0, SEEK_SET));
	}
	ssize_t n = read(fd, buf, sizeof buf);
	printf("read(2) -> %zd%s%s\n", n, n < 0 ? " " : "", n < 0 ? strerror(errno) : "");
	n = write(fd, "x", 1);
	printf("write(2) -> %zd%s%s\n", n, n < 0 ? " " : "", n < 0 ? strerror(errno) : "");
	close(fd);
	int wfd = open(path, O_WRONLY);
	printf("open for writing -> %s\n", wfd == -1 ? strerror(errno) : "ok");
	if (wfd != -1)
		close(wfd);
	printstat("stat .", path);
	DIR *d = opendir(path);
	struct dirent *e;
	while (d && (e = readdir(d))) {
		if (strcmp(e->d_name, ".") == 0 || strcmp(e->d_name, "..") == 0)
			continue;
		snprintf(sub, sizeof sub, "%s/%s", path, e->d_name);
		snprintf(buf, sizeof buf, "stat %s", e->d_name);
		printstat(buf, sub);
	}
	if (d)
		closedir(d);
	return records > 0 ? 0 : 1;
}

/* ---- the facts ---------------------------------------------------------- */

static char dir[64];

static void msleep(int ms) {
	struct timespec ts = { ms / 1000, (ms % 1000) * 1000000L };
	while (nanosleep(&ts, &ts) == -1 && errno == EINTR)
		;
}

/* run runs a shell command and waits until the server has logged what
 * the command's process sent, including its disconnect pulse. */
static void run(const char *fmt, ...) __attribute__((format(printf, 1, 2)));
static void run(const char *fmt, ...) {
	char cmd[512];
	va_list ap;
	va_start(ap, fmt);
	vsnprintf(cmd, sizeof cmd, fmt, ap);
	va_end(ap);
	pthread_mutex_lock(&logmu);
	printf("\n$ %s\n", cmd);
	fflush(stdout);
	pthread_mutex_unlock(&logmu);
	int st = system(cmd);
	msleep(100);
	logf_("  exit status %d\n", WIFEXITED(st) ? WEXITSTATUS(st) : -1);
}

static const char *errname(int e) {
	static char b[64];
	snprintf(b, sizeof b, "%s (%d)", e ? strerror(e) : "ok", e);
	return b;
}

/* calls makes C library calls on base, a directory with a file x and a
 * directory sub, and prints what each returned. The calls that remove x
 * and sub come last. */
static void calls(const char *base) {
	char p[256], q[256];
#define CALL(desc, expr)                                     \
	do {                                                     \
		int r_ = (expr);                                     \
		int e_ = r_ == -1 ? errno : 0;                       \
		logf_("  %-34s -> %s\n", desc, errname(e_));        \
	} while (0)
	snprintf(p, sizeof p, "%s/new", base);
	int fd = open(p, O_WRONLY | O_CREAT | O_EXCL, 0644);
	logf_("  %-34s -> %s\n", "open(new, O_CREAT|O_EXCL)", errname(fd == -1 ? errno : 0));
	if (fd != -1)
		close(fd);
	unlink(p);
	snprintf(p, sizeof p, "%s/y", base);
	CALL("mkdir(y)", mkdir(p, 0755));
	rmdir(p);
	snprintf(p, sizeof p, "%s/x", base);
	snprintf(q, sizeof q, "%s/z", base);
	CALL("rename(x, z)", rename(p, q));
	rename(q, p);
	CALL("chmod(x, 0600)", chmod(p, 0600));
	CALL("chown(x, 0, 0)", chown(p, 0, 0));
	CALL("utime(x, NULL)", utime(p, NULL));
	CALL("truncate(x, 0)", truncate(p, 0));
	snprintf(q, sizeof q, "%s/l", base);
	CALL("link(x, l)", link(p, q));
	CALL("symlink(x, l)", symlink("x", q));
	unlink(q);
	snprintf(p, sizeof p, "%s/nothing", base);
	CALL("open(nothing, O_RDONLY)", open(p, O_RDONLY));
	snprintf(p, sizeof p, "%s/x/below", base);
	CALL("open(x/below, O_RDONLY)", open(p, O_RDONLY));
	snprintf(p, sizeof p, "%s/x", base);
	CALL("open(x, O_DIRECTORY)", open(p, O_RDONLY | O_DIRECTORY));
	fd = open(base, O_RDONLY | O_DIRECTORY);
	logf_("  %-34s -> %s\n", "open(., O_DIRECTORY)", errname(fd == -1 ? errno : 0));
	if (fd != -1) {
		char b[256];
		ssize_t n = _readx(fd, b, sizeof b, _IO_XTYPE_READDIR, NULL, 0);
		logf_("  %-34s -> %s\n", "  _readx(READDIR) on it", errname(n == -1 ? errno : 0));
		struct stat st;
		CALL("  fstatat(it, \"x\")", fstatat(fd, "x", &st, 0));
		close(fd);
	}
	CALL("chdir(.)", chdir(base));
	CALL("chdir(x)", chdir(p));
	chdir("/");
	snprintf(p, sizeof p, "%s/sub", base);
	CALL("unlink(sub)", unlink(p));
	CALL("rmdir(sub)", rmdir(p));
	snprintf(p, sizeof p, "%s/x", base);
	CALL("unlink(x)", unlink(p));
#undef CALL
}

static void showstat(const char *what, const char *path) {
	struct stat st;
	msleep(50);
	if (stat(path, &st) == -1) {
		logf_("  %-36s stat: %s\n", what, strerror(errno));
		return;
	}
	logf_("  %-36s mode %#o uid %d gid %d atime %lld mtime %lld ctime %lld\n", what, (unsigned)st.st_mode, (int)st.st_uid,
		(int)st.st_gid, (long long)st.st_atime, (long long)st.st_mtime, (long long)st.st_ctime);
}

/* metadata changes the mode, owner and times of base/x and base through
 * the path and through a descriptor. It shows what stat reports after each
 * call. */
static void metadata(const char *base) {
	char x[256];
	snprintf(x, sizeof x, "%s/x", base);
	struct utimbuf ut = { 1000000000, 1100000000 };
	struct timespec ts[2] = { { 1200000000, 0 }, { 1300000000, 0 } };
	int fd;
	showstat("x as it is:", x);
	logf_("  chmod(x, 0600) -> %s\n", errname(chmod(x, 0600) == -1 ? errno : 0));
	showstat("x after chmod:", x);
	logf_("  chown(x, 1000, 1001) -> %s\n", errname(chown(x, 1000, 1001) == -1 ? errno : 0));
	showstat("x after chown:", x);
	logf_("  utime(x, atime 1000000000, mtime 1100000000) -> %s\n", errname(utime(x, &ut) == -1 ? errno : 0));
	showstat("x after utime:", x);
	logf_("  utime(x, NULL) -> %s\n", errname(utime(x, NULL) == -1 ? errno : 0));
	showstat("x after utime(NULL):", x);
	logf_("  utimensat(x, 1200000000, 1300000000) -> %s\n", errname(utimensat(AT_FDCWD, x, ts, 0) == -1 ? errno : 0));
	showstat("x after utimensat:", x);
	fd = open(x, O_RDONLY);
	logf_("  fchmod(open x, 0640) -> %s\n", errname(fchmod(fd, 0640) == -1 ? errno : 0));
	logf_("  fchown(open x, 0, 0) -> %s\n", errname(fchown(fd, 0, 0) == -1 ? errno : 0));
	logf_("  futimens(open x, 1200000000, 1300000000) -> %s\n", errname(futimens(fd, ts) == -1 ? errno : 0));
	close(fd);
	showstat("x after fchmod, fchown, futimens:", x);
	showstat("the directory as it is:", base);
	logf_("  chmod(directory, 0700) -> %s\n", errname(chmod(base, 0700) == -1 ? errno : 0));
	showstat("the directory after chmod:", base);
	chmod(base, 0755);
	chmod(x, 0644);
	chown(x, 0, 0);
}

static int facts(void) {
	snprintf(dir, sizeof dir, "/dev/nto2-dirfacts-%d", getpid());
	if (attach(dir) == -1) {
		printf("resmgr_attach %s: %s\n", dir, strerror(errno));
		return 1;
	}
	pthread_t t;
	pthread_create(&t, NULL, serve, NULL);
	printf("# C server at %s; connect defaults set by iofunc_func_init: open %s, unlink %s, rename %s, mknod %s, readlink %s, link %s, mount %s\n",
		dir, cdefault.open ? "yes" : "none", cdefault.unlink ? "yes" : "none", cdefault.rename ? "yes" : "none",
		cdefault.mknod ? "yes" : "none", cdefault.readlink ? "yes" : "none", cdefault.link ? "yes" : "none",
		cdefault.mount ? "yes" : "none");
	printf("# the tools, each with the messages it sent (rx ...) and what the server answered\n");
	run("ls %s", dir);
	run("ls -a %s", dir);
	run("ls -l %s", dir);
	run("ls -ld %s", dir);
	run("ls -l %s/x", dir);
	run("cat %s/x", dir);
	run("cat %s/sub/y", dir);
	run("cat %s/nothing", dir);
	run("cd %s && pwd && ls", dir);
	run("cd %s/sub && pwd && cat y", dir);
	run("cd %s/x", dir);
	run("find %s", dir);
	run("stat %s/x", dir);
	run("echo hi > %s/x", dir);
	run("echo hi > %s/new", dir);
	run("touch %s/x", dir);
	run("rm %s/x", dir);
	run("rm -r %s/sub", dir);
	run("mkdir %s/y", dir);
	run("rmdir %s/sub", dir);
	run("mv %s/x %s/z", dir, dir);
	run("ls %s/..", dir);
	printf("\n# C calls on the C server\n");
	calls(dir);
	printf("\n# opendir, readdir, rewinddir, closedir on the C server\n");
	DIR *d = opendir(dir);
	struct dirent *e;
	int n1 = 0, n2 = 0;
	while (d && (e = readdir(d)))
		n1++;
	if (d) {
		logf_("  rewinddir\n");
		rewinddir(d);
		while ((e = readdir(d)))
			n2++;
		closedir(d);
	}
	msleep(100);
	logf_("  readdir returned %d entries, after rewinddir %d\n", n1, n2);

	printf("\n# what the framework's defaults do with chmod, chown and the times: stat after each call\n");
	metadata(dir);

	/* then QNX's own servers, a qnx6 directory and procnto's /dev/shmem */
	quiet = 1;
	char q6[600], cwd[512];
	if (!getcwd(cwd, sizeof cwd))
		strcpy(cwd, "/tmp");
	snprintf(q6, sizeof q6, "%s/dirfacts-q6-%d", cwd, getpid());
	mkdir(q6, 0755);
	char p[700];
	snprintf(p, sizeof p, "%s/x", q6);
	close(open(p, O_WRONLY | O_CREAT, 0644));
	snprintf(p, sizeof p, "%s/sub", q6);
	mkdir(p, 0755);
	quiet = 0;
	printf("\n# the same C calls on a qnx6 directory (the file system's answers)\n");
	calls(q6);
	quiet = 1;
	snprintf(p, sizeof p, "rm -rf %s", q6);
	system(p);
	quiet = 0;
	printf("\n# the same C calls on /dev/shmem (procnto)\n");
	calls("/dev/shmem");
	printf("\n# the same C calls on /proc (procnto)\n");
	calls("/proc");

	close(link_id);
	resmgr_detach(dpp, link_id, _RESMGR_DETACH_ALL);
	struct stat st;
	printf("\n# detached: stat(%s) -> %s\n", dir, errname(stat(dir, &st) == -1 ? errno : 0));
	return 0;
}

static volatile sig_atomic_t stop;
static void onterm(int s) {
	(void)s;
	stop = 1;
}

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IOLBF, 0);
	if (argc == 3 && strcmp(argv[1], "-raw") == 0)
		return raw(argv[2]);
	if ((argc == 3 || (argc == 4 && strcmp(argv[3], "-rw") == 0)) && strcmp(argv[1], "-serve") == 0) {
		rw = argc == 4;
		if (attach(argv[2]) == -1) {
			printf("resmgr_attach %s: %s\n", argv[2], strerror(errno));
			return 1;
		}
		printf("dirfacts: serving %s\n", argv[2]);
		struct sigaction sa;
		memset(&sa, 0, sizeof sa);
		sa.sa_handler = onterm;
		sigaction(SIGTERM, &sa, NULL);
		sigaction(SIGINT, &sa, NULL);
		pthread_t t;
		sigset_t all, old;
		sigfillset(&all);
		pthread_sigmask(SIG_BLOCK, &all, &old);
		pthread_create(&t, NULL, serve, NULL);
		pthread_sigmask(SIG_SETMASK, &old, NULL);
		while (!stop)
			pause();
		resmgr_detach(dpp, link_id, _RESMGR_DETACH_ALL);
		printf("dirfacts: removed %s, exiting\n", argv[2]);
		return 0;
	}
	if (argc != 1) {
		fprintf(stderr, "usage: dirfacts [-serve PATH [-rw] | -raw PATH]\n");
		return 2;
	}
	return facts();
}
