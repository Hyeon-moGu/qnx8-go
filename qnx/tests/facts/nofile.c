/* Facts about the RLIMIT_NOFILE limits a process starts with on the
 * target.
 *
 * Go raises the soft RLIMIT_NOFILE to the hard limit minus one at start
 * when the soft limit is lower than that (syscall/rlimit.go). On qnx, the
 * process creation of package syscall then uses fork instead of
 * posix_spawn, because only the fork path can give the child the
 * original soft limit back (spawn_qnx.go, canSpawn). Whether that
 * happens depends on the limits the process is started with. This
 * program prints the soft and hard RLIMIT_NOFILE and
 * sysconf(_SC_OPEN_MAX). With an argument, it prints that argument first,
 * to label the line when another program starts it. It states no fact
 * beyond the numbers it prints. It exits 1 only if getrlimit fails.
 */
#include <stdio.h>
#include <sys/resource.h>
#include <unistd.h>

int main(int argc, char **argv) {
	struct rlimit r;
	if (getrlimit(RLIMIT_NOFILE, &r) != 0) {
		perror("getrlimit");
		return 1;
	}
	printf("%s%sRLIMIT_NOFILE soft %lld hard %lld; sysconf(_SC_OPEN_MAX) %ld\n",
	       argc > 1 ? argv[1] : "", argc > 1 ? ": " : "",
	       (long long)r.rlim_cur, (long long)r.rlim_max, sysconf(_SC_OPEN_MAX));
	return 0;
}
