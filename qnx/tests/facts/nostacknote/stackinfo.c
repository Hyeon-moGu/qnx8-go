/* Facts about the main thread's stack of a program that has no QNX stack
 * note, as a pure Go program built by Go's internal linker has none:
 *  - Go's internal linker writes neither the QNX stack note nor
 *    PT_GNU_STACK (gostack).
 *  - Without the note the main thread's stack is mapped RW, not RWX.
 *    Code copied onto it faults with SIGSEGV at its first instruction.
 *    The same holds for a C program whose note was removed after the link
 *    (probe-nonote).
 *  - PT_GNU_STACK plays no part. A C program without the note but with
 *    PT_GNU_STACK RWE gets an RW stack too (probe-nonote-gnurwe). Only a
 *    note with flags 0 gives an RWX stack (probe-execstack).
 *  - The size is the same with and without the note, whose stack size
 *    field the SDP's linker sets to 0. The kernel records a stack of
 *    516 KiB for thread 1. That is a mapping of 512 KiB with the flags
 *    MAP_PRIVATE, MAP_ANON and MAP_STACK and no MAP_LAZY, and a guard page
 *    of 4 KiB below it. /proc/PID/pmap shows the whole 512 KiB in its rsv
 *    field.
 *  - The bytes of os.Args lie in that mapping, so Go code can reach the
 *    main thread's stack through them.
 * build.sh builds the programs and states, on each command line, what
 * each one must show.
 *
 * Usage: stackinfo [gnustack=none|RW|RWE] [note=none|exec|noexec]
 *            [prot=R|RW|RWX] [size=KIB] [exec=yes|no] PROGRAM [ARGS...]
 * stackinfo reads the ELF file PROGRAM and reports its PT_GNU_STACK
 * program header and its QNX stack note. Then it starts PROGRAM with pipes
 * on its standard input and output. PROGRAM follows the protocol of
 * probe.c and gostack/main.go. It prints "ready ADDR" with an address on
 * its main thread's stack and waits. stackinfo then reads the state of
 * thread 1 through DCMD_PROC_TIDSTATUS on /proc/PID/as, which gives its
 * stack pointer and the stack base and size that the kernel records. It
 * reads the state once thread 1 is on that stack. It prints
 * every line of /proc/PID/pmap that overlaps that stack and marks the
 * mapping that holds the stack pointer and the one that holds ADDR. Then
 * it lets PROGRAM go on, and PROGRAM tries to run code copied onto that
 * stack in a child process and prints "exec: yes" or "exec: no". stackinfo
 * compares each observation with its argument and exits 1 when one
 * differs. */
#include <devctl.h>
#include <errno.h>
#include <fcntl.h>
#include <inttypes.h>
#include <spawn.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/procfs.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

#define PT_NOTE_ 4
#define PT_GNU_STACK_ 0x6474e551u
#define PF_X_ 1u
#define PF_W_ 2u
#define PF_R_ 4u
#define QNT_STACK_ 3u

/* ELF64 file and program headers (System V gABI). */
struct ehdr64 {
	unsigned char ident[16];
	uint16_t type, machine;
	uint32_t version;
	uint64_t entry, phoff, shoff;
	uint32_t flags;
	uint16_t ehsize, phentsize, phnum, shentsize, shnum, shstrndx;
};
struct phdr64 {
	uint32_t type, flags;
	uint64_t offset, vaddr, paddr, filesz, memsz, align;
};

#define NKEYS 5

static int bad;

static void check(const char *what, const char *got, const char *want) {
	if (want != NULL && strcmp(got, want) != 0) {
		printf("  FACT DIFFERS: %s is %s, expected %s\n", what, got, want);
		bad = 1;
	}
}

/* elf_facts reports the PT_GNU_STACK of the file, such as "none", "RW" or
 * "RWE". It also reports the QNX stack note of the file, which is "none",
 * "exec" or "noexec". */
static void elf_facts(const char *path, char *gnustack, size_t gl, char *note, size_t nl) {
	FILE *f = fopen(path, "rb");
	struct stat st;
	unsigned char *b;
	const struct ehdr64 *eh;
	int i;
	snprintf(gnustack, gl, "unreadable");
	snprintf(note, nl, "unreadable");
	if (f == NULL || fstat(fileno(f), &st) != 0)
		return;
	b = malloc(st.st_size);
	if (b == NULL || fread(b, 1, st.st_size, f) != (size_t)st.st_size)
		return;
	fclose(f);
	eh = (const struct ehdr64 *)b;
	if (memcmp(eh->ident, "\177ELF", 4) != 0 || eh->ident[4] != 2)
		return;
	snprintf(gnustack, gl, "none");
	snprintf(note, nl, "none");
	for (i = 0; i < eh->phnum; i++) {
		const struct phdr64 *ph = (const struct phdr64 *)(b + eh->phoff + (size_t)i * eh->phentsize);
		if (ph->type == PT_GNU_STACK_) {
			snprintf(gnustack, gl, "%s%s%s", ph->flags & PF_R_ ? "R" : "", ph->flags & PF_W_ ? "W" : "",
				 ph->flags & PF_X_ ? "E" : "");
		} else if (ph->type == PT_NOTE_) {
			uint64_t off = 0;
			while (off + 12 <= ph->filesz) {
				const uint32_t *n = (const uint32_t *)(b + ph->offset + off);
				uint32_t namesz = n[0], descsz = n[1], type = n[2];
				const char *name = (const char *)(n + 3);
				const uint32_t *desc = (const uint32_t *)(b + ph->offset + off + 12 + ((namesz + 3) & ~3u));
				if (namesz == 4 && memcmp(name, "QNX", 4) == 0 && type == QNT_STACK_ && descsz >= 12)
					snprintf(note, nl, "%s (stack size %#x, preallocated %#x, flags %#x)",
						 desc[2] & 1 ? "noexec" : "exec", desc[0], desc[1], desc[2]);
				off += 12 + ((namesz + 3) & ~3u) + ((descsz + 3) & ~3u);
			}
		}
	}
	free(b);
}

/* protstr formats a prot field of /proc/PID/pmap. The field holds the
 * PROT_ bits of sys/mman.h shifted right by 8. The text segment of a
 * program shows 5 (R and X), its data segment 3 (R and W). */
static void protstr(unsigned p, char *s) {
	int n = 0;
	if (p & (PROT_READ >> 8))
		s[n++] = 'R';
	if (p & (PROT_WRITE >> 8))
		s[n++] = 'W';
	if (p & (PROT_EXEC >> 8))
		s[n++] = 'X';
	if (n == 0)
		s[n++] = '-';
	s[n] = 0;
}

/* flagstr names the MAP_ bits of a flags field of /proc/PID/pmap. */
static void flagstr(unsigned fl, char *s, size_t n) {
	snprintf(s, n, "%s%s%s%s", fl & MAP_PRIVATE ? "PRIVATE" : "SHARED", fl & MAP_ANON ? " ANON" : "",
		 fl & MAP_STACK ? " STACK" : "", fl & MAP_LAZY ? " LAZY" : "");
}

/* stackmap is the mapping of /proc/PID/pmap that holds the stack pointer. */
struct stackmap {
	uint64_t vaddr, size, rsv;
	char prot[4];
	int found, hasaddr;
};

/* pmap reads /proc/PID/pmap and prints each mapping that overlaps
 * [lo, hi), marking the ones that hold sp and addr. It returns the one
 * that holds sp in *m. */
static void pmap(pid_t pid, uint64_t lo, uint64_t hi, uint64_t sp, uint64_t addr, struct stackmap *m) {
	char path[64], line[512], pathname[256], asinfo[64], prot[4], maxprot[4], fl[64];
	uint64_t vaddr, size, ino, offset, rsv;
	unsigned flags, p, mp, dev, guard, refcnt, mapcnt;
	FILE *f;
	snprintf(path, sizeof path, "/proc/%d/pmap", pid);
	memset(m, 0, sizeof *m);
	strcpy(m->prot, "?");
	f = fopen(path, "r");
	if (f == NULL) {
		printf("open %s: %s\n", path, strerror(errno));
		return;
	}
	while (fgets(line, sizeof line, f) != NULL) {
		if (sscanf(line, "%" SCNx64 ",%" SCNx64 ",%x,%x,%x,%x,%" SCNx64 ",%" SCNx64 ",%" SCNx64 ",%x,%x,%x,%255[^,],%63s",
			   &vaddr, &size, &flags, &p, &mp, &dev, &ino, &offset, &rsv, &guard, &refcnt, &mapcnt, pathname,
			   asinfo) != 14)
			continue;
		if (vaddr + size <= lo || vaddr >= hi)
			continue;
		protstr(p, prot);
		protstr(mp, maxprot);
		flagstr(flags, fl, sizeof fl);
		printf("  pmap %#" PRIx64 "-%#" PRIx64 ": size %" PRIu64 " KiB, rsv %" PRIu64
		       " KiB, guardsize %u, prot %s, maxprot %s, flags %#x (%s), %s%s%s\n",
		       vaddr, vaddr + size, size >> 10, rsv >> 10, guard, prot, maxprot, flags, fl, pathname,
		       sp >= vaddr && sp < vaddr + size ? " [stack pointer]" : "",
		       addr >= vaddr && addr < vaddr + size ? " [ADDR]" : "");
		if (sp >= vaddr && sp < vaddr + size) {
			m->found = 1;
			m->vaddr = vaddr;
			m->size = size;
			m->rsv = rsv;
			strcpy(m->prot, prot);
			m->hasaddr = addr >= vaddr && addr < vaddr + size;
		}
	}
	fclose(f);
}

int main(int argc, char **argv) {
	static const char *const keys[NKEYS] = {"gnustack=", "note=", "prot=", "size=", "exec="};
	const char *want[NKEYS] = {NULL, NULL, NULL, NULL, NULL};
	char gnustack[16], note[96], word[16], kib[24], line[256], path[64];
	int in[2], out[2], i, k, fd, status;
	struct stackmap m;
	posix_spawn_file_actions_t fa;
	procfs_status st;
	uint64_t addr;
	pid_t pid;
	FILE *f;

	setvbuf(stdout, NULL, _IOLBF, 0);
	for (i = 1; i < argc; i++) {
		for (k = 0; k < NKEYS; k++)
			if (strncmp(argv[i], keys[k], strlen(keys[k])) == 0)
				break;
		if (k == NKEYS)
			break;
		want[k] = argv[i] + strlen(keys[k]);
	}
	if (i == argc) {
		fprintf(stderr, "usage: stackinfo [gnustack=G] [note=N] [prot=P] [size=KIB] [exec=E] PROGRAM [ARGS...]\n");
		return 2;
	}
	argv += i;

	elf_facts(argv[0], gnustack, sizeof gnustack, note, sizeof note);
	printf("%s: PT_GNU_STACK: %s\n", argv[0], gnustack);
	printf("%s: QNX stack note: %s\n", argv[0], note);
	check("PT_GNU_STACK", gnustack, want[0]);
	if (sscanf(note, "%15s", word) != 1)
		word[0] = 0;
	check("the QNX stack note", word, want[1]);

	if (pipe(in) != 0 || pipe(out) != 0) {
		printf("pipe: %s\n", strerror(errno));
		return 1;
	}
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, in[0], 0);
	posix_spawn_file_actions_adddup2(&fa, out[1], 1);
	posix_spawn_file_actions_addclose(&fa, in[1]);
	posix_spawn_file_actions_addclose(&fa, out[0]);
	if ((errno = posix_spawn(&pid, argv[0], &fa, NULL, argv, environ)) != 0) {
		printf("posix_spawn %s: %s\n", argv[0], strerror(errno));
		return 1;
	}
	close(in[0]);
	close(out[1]);
	f = fdopen(out[0], "r");
	if (f == NULL || fgets(line, sizeof line, f) == NULL || sscanf(line, "ready %" SCNx64, &addr) != 1) {
		printf("no ready line from %s\n", argv[0]);
		return 1;
	}

	/* A Go program runs goroutines on stacks of its own. Thread 1 is on
	 * the stack the kernel records for it while it is in a call of the C
	 * library, as it is once the program waits for its input. So the state
	 * is read again, for at most two seconds, until the stack pointer lies
	 * in that stack. */
	snprintf(path, sizeof path, "/proc/%d/as", pid);
	fd = open(path, O_RDONLY);
	for (i = 0;; i++) {
		memset(&st, 0, sizeof st);
		st.tid = 1;
		if (fd < 0 || (errno = devctl(fd, DCMD_PROC_TIDSTATUS, &st, sizeof st, NULL)) != 0) {
			printf("DCMD_PROC_TIDSTATUS on %s: %s\n", path, strerror(errno));
			return 1;
		}
		if ((st.sp >= st.stkbase && st.sp < st.stkbase + st.stksize) || i == 200)
			break;
		usleep(10000);
	}
	printf("thread %d: stack pointer %#" PRIx64 ", stack base %#" PRIx64 ", stack size %u KiB, ADDR %#" PRIx64 "\n",
	       (int)st.tid, (uint64_t)st.sp, (uint64_t)st.stkbase, (unsigned)(st.stksize >> 10), addr);
	close(fd);
	pmap(pid, st.stkbase, st.stkbase + st.stksize, st.sp, addr, &m);
	snprintf(kib, sizeof kib, "%" PRIu64, m.size >> 10);
	printf("main thread stack: prot %s, size %s KiB, rsv %" PRIu64 " KiB, ADDR %s\n", m.prot, kib, m.rsv >> 10,
	       m.hasaddr ? "in the same mapping" : "elsewhere");
	check("the protection of the main thread's stack", m.prot, want[2]);
	check("the size in KiB of the main thread's stack", kib, want[3]);
	if (!m.hasaddr) {
		printf("  FACT DIFFERS: ADDR is not in the mapping of the stack pointer\n");
		bad = 1;
	}

	if (write(in[1], "go\n", 3) != 3) {
		printf("write: %s\n", strerror(errno));
		return 1;
	}
	word[0] = 0;
	while (fgets(line, sizeof line, f) != NULL) {
		fputs(line, stdout);
		if (strncmp(line, "exec: ", 6) == 0)
			sscanf(line + 6, "%15s", word);
	}
	if (waitpid(pid, &status, 0) != pid || !WIFEXITED(status) || WEXITSTATUS(status) != 0) {
		printf("  FACT DIFFERS: %s did not exit 0 (status %#x)\n", argv[0], status);
		bad = 1;
	}
	check("execution on the main thread's stack", word, want[4]);
	printf("%s\n", bad ? "observations differ from the stated facts" : "ok");
	return bad;
}
