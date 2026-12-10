/* Facts about who runs C constructors in a QNX 8.0 program. They are the
 * same on x86_64 and aarch64le.
 *  - An executable can have a custom _start that calls _init_libc the way
 *    rt0_qnx_amd64.s and rt0_qnx_arm64.s do, and then main, without
 *    walking the init arrays. Such an executable never runs the
 *    constructors it contains.
 *  - A constructor in a shared library that the executable links runs
 *    anyway, once, before _start is entered. The loader runs the init
 *    arrays of shared libraries. The _argv of libc is already set when
 *    the constructor runs.
 *  - _init_libc alone leaves _argc, _argv and environ equal to the
 *    arguments of main. malloc and pthread_create work.
 *  - Linked with the SDP's start files, the same main.c runs both
 *    constructors once.
 * So a cgo program, whose C code may have constructors, must be linked
 * with the SDP's start files, that is externally. Otherwise rt0 must walk
 * the init arrays of the executable itself.
 * Run it in two forms:
 *   cgo-start-own own   the _start of start.S, linked -nostartfiles
 *   cgo-start-crt crt   the same main.c linked with the SDP's start files
 * The program exits 1 when an observation differs from these facts. */
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern int lib_ctor_ran, lib_ctor_saw_argv;
extern int _argc;
extern char **_argv;
extern char **environ;

static int exe_ctor_ran;

__attribute__((constructor)) static void exe_ctor(void) { exe_ctor_ran++; }

static int lib_ctor_before = -1, exe_ctor_before = -1;

/* start.S calls before_init_libc before _init_libc. cgo-start-crt does
 * not call it. */
void before_init_libc(void) {
	lib_ctor_before = lib_ctor_ran;
	exe_ctor_before = exe_ctor_ran;
}

static void *thr(void *a) { return a; }

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

int main(int argc, char **argv, char **envp) {
	int own = argc > 1 && strcmp(argv[1], "own") == 0;
	printf("%s\n", own ? "own _start: _init_libc, then main; init arrays not walked"
			   : "SDP start files (crt1.o and the others)");
	printf("  constructor in the executable ran %d time(s)\n", exe_ctor_ran);
	printf("  constructor in the shared library ran %d time(s); libc's _argv was %s when it ran\n", lib_ctor_ran,
	       lib_ctor_saw_argv ? "set" : "not yet set");
	if (own) {
		printf("  before _init_libc was called: the executable's constructor had run %d time(s), the library's %d time(s)\n",
		       exe_ctor_before, lib_ctor_before);
		if (exe_ctor_ran != 0 || exe_ctor_before != 0)
			fail("the executable's constructor ran without the start files");
		if (lib_ctor_before != 1)
			fail("the library's constructor had not run before _init_libc");
	} else if (exe_ctor_ran != 1)
		fail("the executable's constructor did not run once with the start files");
	if (lib_ctor_ran != 1)
		fail("the library's constructor did not run once");
	if (!lib_ctor_saw_argv)
		fail("libc's _argv was not set when the library's constructor ran");

	void *m = malloc(100);
	pthread_t t;
	void *r = NULL;
	int pc = pthread_create(&t, NULL, thr, m);
	if (pc == 0)
		pthread_join(t, &r);
	int libc = _argc == argc && _argv == argv && environ == envp && m && pc == 0 && r == m;
	printf("  libc state: _argc %s argc, _argv %s argv, environ %s envp; malloc %s; pthread_create %s\n",
	       _argc == argc ? "==" : "!=", _argv == argv ? "==" : "!=", environ == envp ? "==" : "!=",
	       m ? "works" : "FAILS", pc == 0 && r == m ? "works" : "FAILS");
	if (!libc)
		fail("libc is not initialised as stated");
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
