/* Shared library of cgo-start (see main.c). The executable links it with
 * DT_NEEDED. Its constructor records that it ran, and whether the _argv
 * of libc was set at that time. _init_libc sets _argv. */
extern char **_argv;

int lib_ctor_ran;
int lib_ctor_saw_argv; /* libc's _argv was set when the constructor ran */

__attribute__((constructor)) static void lib_ctor(void) {
	lib_ctor_ran++;
	lib_ctor_saw_argv = _argv != 0;
}
