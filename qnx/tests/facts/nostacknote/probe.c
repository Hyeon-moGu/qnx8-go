/* probe is the C program that stackinfo.c starts and inspects (see
 * stackinfo.c for the facts). It prints "ready ADDR", where ADDR is the
 * address of a local variable of main and so lies on the main thread's
 * stack. Then it waits for a line on its standard input. Then, in a child
 * process with RLIMIT_CORE 0, it copies a function that returns 42 onto
 * the main thread's stack and calls it. It prints one line that starts
 * with "exec: yes" when the code ran and "exec: no" when the child died of
 * a signal. */
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/wait.h>
#include <unistd.h>

/* run_on_stack copies a function that returns 42 onto the current stack
 * and calls it. */
static int run_on_stack(void) {
#if defined(__x86_64__)
	static const unsigned char ret42[] = {0xb8, 0x2a, 0, 0, 0, 0xc3}; /* mov $42, %eax; ret */
#elif defined(__aarch64__)
	static const unsigned char ret42[] = {0x40, 0x05, 0x80, 0x52, 0xc0, 0x03, 0x5f, 0xd6}; /* mov w0, #42; ret */
#endif
	unsigned char code[16] __attribute__((aligned(16)));
	int (*volatile fn)(void) = (int (*)(void))(void *)code;
	memcpy(code, ret42, sizeof ret42);
	__builtin___clear_cache((char *)code, (char *)code + sizeof ret42);
	return fn();
}

int main(void) {
	volatile char local[64];
	char line[16];
	int status;
	pid_t pid;

	setvbuf(stdout, NULL, _IOLBF, 0);
	local[0] = 0;
	printf("ready %p\n", (void *)local);
	if (fgets(line, sizeof line, stdin) == NULL)
		return 2;
	pid = fork();
	if (pid == 0) {
		struct rlimit rl = {0, 0};
		setrlimit(RLIMIT_CORE, &rl);
		_exit(run_on_stack());
	}
	if (pid < 0 || waitpid(pid, &status, 0) != pid) {
		printf("exec: error (fork or waitpid failed)\n");
		return 1;
	}
	if (WIFEXITED(status) && WEXITSTATUS(status) == 42)
		printf("exec: yes (the code returned 42)\n");
	else if (WIFSIGNALED(status))
		printf("exec: no (the child died of signal %d, %s)\n", WTERMSIG(status), strsignal(WTERMSIG(status)));
	else
		printf("exec: error (the child exited %d)\n", WIFEXITED(status) ? WEXITSTATUS(status) : -1);
	return 0;
}
