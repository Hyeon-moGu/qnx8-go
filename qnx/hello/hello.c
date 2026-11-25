/* M0 smoke test: a C program built with the SDP's qcc. */
#include <stdio.h>
#include <sys/utsname.h>

int main(void)
{
    struct utsname u;

    if (uname(&u) != 0) {
        perror("uname");
        return 1;
    }
    printf("hello from %s %s %s %s\n", u.sysname, u.release, u.version, u.machine);
    return 0;
}
