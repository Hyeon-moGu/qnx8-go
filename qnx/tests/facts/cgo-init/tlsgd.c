/* Library of cgo-init that main.c loads with dlopen. Its thread-local
 * variable is accessed with the general-dynamic model, the default of
 * -fPIC. It is the comparison for tlsie.c. */
__thread long gd_var = 0x8888;

long gd_read(void) { return gd_var; }
