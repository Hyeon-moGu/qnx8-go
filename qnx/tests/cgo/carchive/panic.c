/* A C program that calls an exported Go function that panics. Nothing
 * recovers the panic, so the Go runtime ends the program. It prints the
 * panic and the stack of the goroutine to standard error. A Go program
 * would then exit with status 2. In a library the runtime raises SIGABRT
 * instead, on every system, because the process belongs to the C program.
 * The call does not return.
 * A run that prints "FAIL" or does not end with SIGABRT is wrong. */
#include <stdio.h>

#include "libgolib.h"

int main(void) {
	printf("GoAddInt(2, 3) = %d\n", GoAddInt(2, 3));
	printf("calling GoPanic\n");
	fflush(stdout);
	GoPanic();
	printf("FAIL: GoPanic returned\n");
	return 0;
}
