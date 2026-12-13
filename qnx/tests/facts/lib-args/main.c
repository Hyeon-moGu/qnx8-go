/* Facts for the c-archive and c-shared build modes of Go: where code that
 * runs from an init array finds the arguments, the environment and the
 * auxiliary vector of the program. Init-array functions receive no
 * arguments on QNX (see cgo-init). The facts are the same on x86_64 and
 * aarch64le.
 *  - The variables _argc, _argv, environ and _auxv of the C library are
 *    set when an init-array function runs. This holds in the executable,
 *    in a shared library that the executable links, whose function runs
 *    before _start, and in a library loaded with dlopen.
 *  - _argv is the argv of main. It is the vector on the initial stack:
 *    environ is &_argv[_argc + 1], and _auxv is the address after the
 *    NULL that ends the environment. Code that has argv can walk to the
 *    environment and the auxiliary vector, as the start of a Go program
 *    does.
 *  - dlsym(RTLD_DEFAULT, "_argc") and dlsym(RTLD_DEFAULT, "_argv") work
 *    from an init-array function in all three places, also inside
 *    dlopen, and return the addresses that the code itself uses.
 *  - setenv of a new variable moves environ away from the initial stack
 *    and leaves the vector on the stack as it was. setenv of a variable
 *    that exists changes neither that vector nor its strings. So a
 *    reader of the initial vector sees the environment the program was
 *    started with.
 * Run it as: lib-args one two
 * The program exits 1 when an observation differs from these facts. */
#include <dlfcn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>

#include "rec.h"

extern int _argc;
extern char **_argv;
extern char **environ;

extern struct rec exe_rec, dep_rec;

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

static const char *eq(int same) { return same ? "==" : "!="; }

static void report(const char *who, struct rec *r, int argc, char **argv, char **envp, void *auxv) {
	printf("%s (ran %d time(s)):\n", who, r->ran);
	printf("  _argc %s argc of main, _argv %s argv of main, environ %s &argv[argc+1], _auxv %s the address after the environment\n",
	       eq(r->argc == argc), eq(r->argv == argv), eq(r->env == envp), eq(r->auxv == auxv));
	printf("  dlsym(RTLD_DEFAULT, \"_argc\") %s &_argc, dlsym(RTLD_DEFAULT, \"_argv\") %s &_argv\n",
	       eq(r->dl_argc != NULL && r->dl_argc == r->own_argc), eq(r->dl_argv != NULL && r->dl_argv == r->own_argv));
	if (r->ran != 1)
		fail("the init-array function did not run once");
	if (r->argc != argc || r->argv != argv || r->env != envp || r->auxv != auxv)
		fail("a variable of the C library was not set as stated");
	if (r->dl_argc == NULL || r->dl_argc != r->own_argc || r->dl_argv == NULL || r->dl_argv != r->own_argv)
		fail("dlsym did not find _argc or _argv");
}

int main(int argc, char **argv) {
	/* The initial stack, walked the way the Go runtime walks it. */
	char **envp = argv + argc + 1;
	char **p = envp;
	int nenv = 0;
	while (*p) {
		p++;
		nenv++;
	}
	void *auxv = p + 1;

	printf("main: argc %d, %d environment variables, _auxv %s the address after the environment\n", argc, nenv,
	       eq((void *)_auxv == auxv));
	report("init-array function in the executable", &exe_rec, argc, argv, envp, auxv);
	report("init-array function in a shared library that the executable links", &dep_rec, argc, argv, envp, auxv);

	void *h = dlopen("libargsdl.so", RTLD_NOW);
	if (!h) {
		printf("dlopen(\"libargsdl.so\"): %s\n", dlerror());
		fail("dlopen failed");
	} else {
		struct rec *r = dlsym(h, "dl_rec");
		if (!r)
			fail("dlsym(\"dl_rec\") failed");
		else
			report("init-array function in a library loaded with dlopen", r, argc, argv, envp, auxv);
	}

	/* setenv and the initial vector. */
	char *first = envp[0];
	char *firstcopy = first ? strdup(first) : NULL;
	char *name = NULL;
	if (first && strchr(first, '=')) {
		name = strdup(first);
		*strchr(name, '=') = 0;
	}
	setenv("QNX8GO_LIB_ARGS_NEW", "1", 1);
	int moved = environ != envp;
	int kept = 1, n = 0;
	for (p = envp; *p; p++)
		n++;
	if (n != nenv || envp[0] != first)
		kept = 0;
	printf("after setenv of a new variable: environ %s &argv[argc+1], the vector on the stack has %d variables, as before: %s\n",
	       eq(!moved), n, kept ? "yes" : "no");
	if (!moved || !kept)
		fail("setenv of a new variable did not leave the initial vector alone");
	if (name) {
		setenv(name, "qnx8go-changed", 1);
		int same = envp[0] == first && strcmp(envp[0], firstcopy) == 0;
		printf("after setenv of the first variable of the initial vector: its entry and its string on the stack are unchanged: %s, getenv returns the new value: %s\n",
		       same ? "yes" : "no", strcmp(getenv(name), "qnx8go-changed") == 0 ? "yes" : "no");
		if (!same)
			fail("setenv of an existing variable changed the initial vector");
	}
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
