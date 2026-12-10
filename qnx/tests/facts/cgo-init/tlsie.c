/* Library of cgo-init that main.c loads with dlopen. Its thread-local
 * variable is accessed with the initial-exec model, the way the c-shared
 * build mode of Go accesses g. */
__thread long ie_var __attribute__((tls_model("initial-exec"))) = 0x7777;

long ie_read(void) { return ie_var; }
