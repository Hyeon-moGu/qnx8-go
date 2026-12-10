/* Shared library of cgo-tlslib (see main.c), built with -fPIC. Its
 * accesses to the exported l_init and l_zero use the general-dynamic
 * model. Its accesses to l_local use the local-dynamic model. */
__thread long l_init = 0x5555555555555555;	/* .tdata */
__thread long l_zero;				/* .tbss */
static __thread long l_local = 0x6666666666666666; /* .tdata, not exported */

long *lib_init_addr(void) { return &l_init; }
long *lib_zero_addr(void) { return &l_zero; }
long *lib_local_addr(void) { return &l_local; }
