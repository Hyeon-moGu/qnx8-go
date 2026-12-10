/* Shared library of cgo-init (see main.c). The executable links it with
 * DT_NEEDED. Its init-array function records the argc, argv and envp it
 * was called with, in the form glibc passes them. They are only compared,
 * never dereferenced. */
int lib_argc;
char **lib_argv, **lib_envp;
int lib_ran;

__attribute__((constructor)) static void lib_ctor(int argc, char **argv, char **envp) {
	lib_argc = argc;
	lib_argv = argv;
	lib_envp = envp;
	lib_ran++;
}
