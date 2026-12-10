/* Facts for the c-archive and c-shared build modes of Go:
 *  - Init-array functions receive no arguments. A function declared
 *    (int, char **, char **) sees an argv and an envp that differ from
 *    those of main. This holds in the executable, linked with the SDP's
 *    start files, and in a shared library it links, on both
 *    architectures. A Go library must find argv elsewhere, in _argc,
 *    _argv and environ of libc (see cgo-start).
 *  - A library with an initial-exec thread-local variable works when the
 *    executable links it (DT_NEEDED). The variable reads its initial
 *    value in main and in a new thread.
 *  - A library with a general-dynamic thread-local variable can be
 *    loaded with dlopen. The variable reads its initial value in main and
 *    in a new thread.
 *  - A library with an initial-exec thread-local variable cannot be used
 *    through dlopen. On x86_64, the linker marks it DF_STATIC_TLS, and
 *    dlopen fails with "DF_STATIC_TLS is not supported". On aarch64le, the
 *    library carries no DF_STATIC_TLS flag, as readelf -d on the host
 *    shows. dlopen succeeds, but the variable then reads values that are
 *    not its initial value, in main and in a new thread.
 * The program exits 1 when an observation differs from these facts. */
#include <dlfcn.h>
#include <pthread.h>
#include <stdio.h>
#include <string.h>

extern int lib_argc, lib_ran;
extern char **lib_argv, **lib_envp;
long ien_read(void);

static int exe_argc, exe_ran;
static char **exe_argv, **exe_envp;

__attribute__((constructor)) static void exe_ctor(int argc, char **argv, char **envp) {
	exe_argc = argc;
	exe_argv = argv;
	exe_envp = envp;
	exe_ran++;
}

static int bad;

static void fail(const char *what) {
	printf("  FACT DIFFERS: %s\n", what);
	bad = 1;
}

/* args returns 1 if the init-array function received the argv or the envp
 * of main. */
static int args(const char *who, int ran, int c, char **v, char **e, int argc, char **argv, char **envp) {
	printf("%s init-array function (ran %d time(s)): its argc %s main's, argv %s main's%s, envp %s main's%s\n", who,
	       ran, c == argc ? "==" : "!=", v == argv ? "==" : "!=", v ? "" : " (NULL)", e == envp ? "==" : "!=",
	       e ? "" : " (NULL)");
	if (ran != 1)
		fail("an init-array function did not run once");
	return v == argv || e == envp;
}

typedef long (*readfn)(void);

static void *call(void *f) { return (void *)((readfn)f)(); }

static char dlerr[256];

/* try_dlopen loads lib with dlopen and reads its variable through sym, in
 * this thread and in a new one. It returns -1 if dlopen or dlsym fails,
 * and dlerr says why dlopen failed. It returns 1 if both reads give want,
 * and 0 otherwise. */
static int try_dlopen(const char *lib, const char *sym, long want) {
	void *h = dlopen(lib, RTLD_NOW);
	if (!h) {
		const char *e = dlerror();
		snprintf(dlerr, sizeof dlerr, "%s", e ? e : "(no dlerror text)");
		printf("dlopen(\"%s\", RTLD_NOW): failed: %s\n", lib, dlerr);
		return -1;
	}
	readfn f = (readfn)dlsym(h, sym);
	if (!f) {
		printf("dlopen(\"%s\", RTLD_NOW): succeeded, but dlsym(\"%s\") failed\n", lib, sym);
		return -1;
	}
	long m = f();
	pthread_t t;
	void *r = NULL;
	pthread_create(&t, NULL, call, (void *)f);
	pthread_join(t, &r);
	printf("dlopen(\"%s\", RTLD_NOW): succeeded; %s() reads %#lx in main and %#lx in a new thread (initial value %#lx)\n",
	       lib, sym, m, (long)r, want);
	return m == want && (long)r == want;
}

int main(int argc, char **argv, char **envp) {
	if (args("executable's", exe_ran, exe_argc, exe_argv, exe_envp, argc, argv, envp))
		fail("the executable's init-array function received main's argv or envp");
	if (args("shared library's", lib_ran, lib_argc, lib_argv, lib_envp, argc, argv, envp))
		fail("the library's init-array function received main's argv or envp");

	pthread_t t;
	void *r = NULL;
	pthread_create(&t, NULL, call, (void *)ien_read);
	pthread_join(t, &r);
	printf("libcgoinitien.so (initial-exec, linked by the executable): ien_read() reads %#lx in main and %#lx in a new thread (initial value 0x7777)\n",
	       ien_read(), (long)r);
	if (ien_read() != 0x7777 || (long)r != 0x7777)
		fail("the initial-exec variable of a linked library does not read its initial value");

	if (try_dlopen("libcgoinitgd.so", "gd_read", 0x8888) != 1)
		fail("the general-dynamic variable of a dlopened library does not read its initial value");

	int ie = try_dlopen("libcgoinitie.so", "ie_read", 0x7777);
#if defined(__x86_64__)
	if (!(ie == -1 && strstr(dlerr, "DF_STATIC_TLS")))
		fail("dlopen of the initial-exec library did not fail with DF_STATIC_TLS");
#else
	if (ie != 0)
		fail("dlopen of the initial-exec library did not succeed with wrong values");
#endif
	printf("%s\n", bad ? "result: an observation differs from the stated facts" : "result: as stated");
	return bad;
}
