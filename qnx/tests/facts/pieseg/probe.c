/* Prints the address of main. pieseg.c starts this program. */
#include <stdio.h>

int main(void)
{
	printf("main at %p\n", (void *)main);
	return 0;
}
