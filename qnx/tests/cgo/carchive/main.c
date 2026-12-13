/* A C program that links the Go library golib and calls its exported
 * functions. It checks:
 *   - arguments and results of the usual C types, two results, and more
 *     arguments than there are argument registers
 *   - strings passed both ways, and memory of C that Go fills
 *   - a C function that Go calls back, and that calls Go again
 *   - package net inside the library: a TCP round trip over loopback
 *   - os.Args: Go sees the arguments of main
 *   - the environment: Go sees the variables the program was started
 *     with. A variable that C sets later with setenv is not seen, as on
 *     other systems, because Go reads the environment when it starts.
 * Run it as: QNX8GO_CBM=some-value ./carchive-main one 'two words'
 * It prints one line per check and exits with status 1 if a check failed. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "libgolib.h"

static int failed;

static void check(const char *what, int ok) {
	printf("%s: %s\n", ok ? "ok" : "FAIL", what);
	if (!ok)
		failed = 1;
}

static int twice(int x) { return 2 * x; }

/* viago calls Go from a function that Go called. */
static int viago(int x) { return GoAddInt(x, 100); }

int main(int argc, char **argv) {
	check("int: GoAddInt(2, 3) == 5", GoAddInt(2, 3) == 5);
	check("signed char, unsigned char, short: GoAddChar(-100, 200) == 100", GoAddChar(-100, 200) == 100);
	check("long, unsigned long, long long: GoMulLong(-3000000000, 3) == -9000000000",
	      GoMulLong(-3000000000L, 3UL) == -9000000000LL);
	check("uint64_t, uint32_t: GoAddUint64(1 << 63, 7)", GoAddUint64(UINT64_C(1) << 63, 7) == (UINT64_C(1) << 63) + 7);
	check("float: GoHalfFloat(5) == 2.5", GoHalfFloat(5.0f) == 2.5f);
	check("double: GoMulDouble(1.5, -4) == -6", GoMulDouble(1.5, -4.0) == -6.0);
	struct GoDivMod_return dm = GoDivMod(47, 5);
	check("two results: GoDivMod(47, 5) == (9, 2)", dm.r0 == 9 && dm.r1 == 2);
	check("ten arguments, some on the stack: GoMany(1, ..., 10) == 55",
	      GoMany(1, 2, 3.0, 4, 5, 6.0, 7, 8, 9.0, 10) == 55.0);

	check("C string to Go: GoStrLen(\"QNX OS 8.0\") == 10", GoStrLen("QNX OS 8.0") == 10);
	char *up = GoUpper("go on qnx");
	check("Go string to C: GoUpper(\"go on qnx\") is \"GO ON QNX\"", up && strcmp(up, "GO ON QNX") == 0);
	free(up);
	unsigned char buf[64];
	memset(buf, 0, sizeof buf);
	GoFill(buf + 8, 48, 0xa5);
	int fill = 1;
	for (int i = 0; i < 64; i++)
		if (buf[i] != ((i >= 8 && i < 56) ? 0xa5 : 0))
			fill = 0;
	check("memory of C filled by Go: GoFill wrote 48 bytes and no others", fill);

	check("Go calls a C function: GoSumCallback(twice, 100) == 10100", GoSumCallback(twice, 100) == 10100);
	check("that C function calls Go again: GoSumCallback(viago, 10) == 1055", GoSumCallback(viago, 10) == 1055);

	char *echo = GoEcho("over loopback");
	check("package net in the library: GoEcho returned what it sent over TCP", echo && strcmp(echo, "over loopback") == 0);
	free(echo);

	int same = GoArgc() == argc;
	printf("os.Args as Go sees it:");
	for (int i = 0; i < GoArgc(); i++) {
		char *a = GoArg(i);
		printf(" [%s]", a ? a : "(null)");
		if (i >= argc || !a || strcmp(a, argv[i]) != 0)
			same = 0;
		free(a);
	}
	printf("\n");
	check("os.Args has the arguments of main", same);

	const char *want = getenv("QNX8GO_CBM");
	char *got = GoGetenv("QNX8GO_CBM");
	printf("QNX8GO_CBM as C sees it: %s, as Go sees it: %s\n", want ? want : "(not set)", got ? got : "(not set)");
	check("Go sees the environment variable QNX8GO_CBM of the start", want && got && strcmp(want, got) == 0);
	free(got);
	char *path = GoGetenv("PATH");
	check("Go sees PATH as C does", path && getenv("PATH") && strcmp(path, getenv("PATH")) == 0);
	free(path);
	setenv("QNX8GO_CBM_LATER", "1", 1);
	got = GoGetenv("QNX8GO_CBM_LATER");
	check("a variable that C sets after the start is not in Go's environment", got == NULL);
	free(got);

	printf("%s\n", failed ? "FAIL" : "PASS");
	return failed;
}
