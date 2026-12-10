/* Facts about the stack protection of a program that the SDP's GCC driver
 * links with -no-pie, as the external link of a cgo program by cmd/link
 * does. They hold on x86_64 and aarch64le:
 *  - ld writes a "QNX" note of type QNT_STACK. Its flags say "not
 *    executable" unless the link has -z execstack. The default and
 *    -z noexecstack give flags 1, and -z execstack gives 0. The note does
 *    not follow PT_GNU_STACK.
 *  - On x86_64, none of the start files the driver links has a
 *    .note.GNU-stack section. These are crt1.o, crti.o, crtbegin.o,
 *    crtend.o and crtn.o. The C compiler emits none either. With no such
 *    section in any input, the executable has no PT_GNU_STACK at all.
 *    When another input has one, as the go.o of Go does, ld warns
 *    "missing .note.GNU-stack section implies executable stack". The
 *    warning names crtn.o. ld then makes PT_GNU_STACK RWE, while the QNX
 *    note still says not executable. Here main.c assembled with
 *    --noexecstack stands for go.o.
 *  - On aarch64le, crtbegin.o and crtend.o have the section, and
 *    PT_GNU_STACK is RW in both links, without a warning.
 *  - The stack of the main thread is executable exactly when the QNX note
 *    says so, regardless of PT_GNU_STACK. With RWE and the note's flags
 *    set to 1 after the link, the stack is not executable. With RW and the
 *    flags set to 0, it is.
 *  - The stack of a new pthread with default attributes is never
 *    executable, even when the note says the stack is.
 * So -Wl,-z,noexecstack in a cgo link on qnx makes PT_GNU_STACK RW and
 * removes the x86_64 warning. Without it, the stacks are still not
 * executable. build.sh links the variants and states, on each command
 * line, what each one must show.
 *
 * Usage: cgo-execstack-VARIANT gnustack=none|RW|RWE note=none|exec|noexec
 *            main=exec|noexec thread=exec|noexec
 * The program reads the ELF file of its executable (argv[0]). It reports
 * its PT_GNU_STACK program header and the flags of the QNX stack note. That
 * note is the "QNX" note of type QNT_STACK, which is 3. Its three 32-bit
 * words are the stack size, the preallocated size and the flags. Bit 0 of
 * the flags, QNX_STACK_NOTEXECUTABLE, marks the stack not executable.
 * Then the program copies a function that returns 42 onto the stack of the
 * main thread and of a new pthread, and calls it. Each attempt runs in a
 * separate child process with RLIMIT_CORE 0, so that a child that dies
 * leaves no core file. The child exits 42 when the code ran, or dies of a
 * signal when the stack is not executable. The program compares each
 * observation with the argument and exits 1 when one differs. */
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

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

static int bad;

static void check(const char *what, const char *got, const char *want) {
	if (strcmp(got, want) != 0) {
		printf("  FACT DIFFERS: %s is %s, expected %s\n", what, got, want);
		bad = 1;
	}
}

/* elf_facts writes the ELF facts of the file to gnustack and note.
 * gnustack is "none" or the flags of PT_GNU_STACK, such as "RW" or "RWE".
 * note is "none", "exec" or "noexec". */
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

/* Copies a function that returns 42 onto the current stack and calls it. */
static int run_on_stack(void) {
#if defined(__x86_64__)
	static const unsigned char ret42[] = {0xb8, 0x2a, 0, 0, 0, 0xc3}; /* mov $42, %eax; ret */
#elif defined(__aarch64__)
	static const unsigned char ret42[] = {0x40, 0x05, 0x80, 0x52, 0xc0, 0x03, 0x5f, 0xd6}; /* mov w0, #42; ret */
#endif
	unsigned char code[16] __attribute__((aligned(16)));
	int (*volatile fn)(void) = (int (*)(void))(void *)code;
	memcpy(code, ret42, sizeof ret42);
	__builtin___clear_cache((char *)code, (char *)code + sizeof ret42);
	return fn();
}

static void *thread_main(void *arg) {
	(void)arg;
	_exit(run_on_stack());
}

/* Runs the code in a child process, on the stack of the main thread when
 * thread is 0 or of a new pthread when it is 1. Returns "exec" or
 * "noexec". */
static const char *attempt(int thread, char *detail, size_t dl) {
	int status;
	pid_t pid;
	fflush(stdout);
	pid = fork();
	if (pid == 0) {
		struct rlimit rl = {0, 0};
		pthread_t t;
		setrlimit(RLIMIT_CORE, &rl);
		if (!thread)
			_exit(run_on_stack());
		if (pthread_create(&t, NULL, thread_main, NULL) != 0)
			_exit(3);
		pthread_join(t, NULL);
		_exit(4);
	}
	if (pid < 0 || waitpid(pid, &status, 0) != pid) {
		snprintf(detail, dl, "fork or waitpid failed");
		return "error";
	}
	if (WIFEXITED(status) && WEXITSTATUS(status) == 42) {
		snprintf(detail, dl, "the code returned 42");
		return "exec";
	}
	if (WIFSIGNALED(status)) {
		snprintf(detail, dl, "the child died of signal %d (%s)", WTERMSIG(status), strsignal(WTERMSIG(status)));
		return "noexec";
	}
	snprintf(detail, dl, "the child exited %d", WIFEXITED(status) ? WEXITSTATUS(status) : -1);
	return "error";
}

int main(int argc, char **argv) {
	char gnustack[16], note[96], noteword[16], detail[128];
	const char *want[4] = {"?", "?", "?", "?"};
	static const char *const keys[4] = {"gnustack=", "note=", "main=", "thread="};
	const char *r;
	int i, k;
	for (i = 1; i < argc; i++)
		for (k = 0; k < 4; k++)
			if (strncmp(argv[i], keys[k], strlen(keys[k])) == 0)
				want[k] = argv[i] + strlen(keys[k]);
	elf_facts(argv[0], gnustack, sizeof gnustack, note, sizeof note);
	printf("PT_GNU_STACK: %s\n", gnustack);
	printf("QNX stack note: %s\n", note);
	check("PT_GNU_STACK", gnustack, want[0]);
	if (sscanf(note, "%15s", noteword) != 1)
		noteword[0] = '\0';
	check("the QNX stack note", noteword, want[1]);
	r = attempt(0, detail, sizeof detail);
	printf("main thread stack: %s (%s)\n", r, detail);
	check("the main thread's stack", r, want[2]);
	r = attempt(1, detail, sizeof detail);
	printf("new pthread stack: %s (%s)\n", r, detail);
	check("a new pthread's stack", r, want[3]);
	printf("%s\n", bad ? "observations differ from the stated facts" : "ok");
	return bad;
}
