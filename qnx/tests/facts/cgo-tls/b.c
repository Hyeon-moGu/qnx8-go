/* Second object of cgo-tls (see main.c). It defines thread-local
 * variables that main.c uses. */
__thread long b_init = 0x2222222222222222;	/* .tdata */
__thread long b_zero;				/* .tbss */
__thread int b_init32 = 0x33333333;		/* .tdata */

/* Addresses as this object computes them, compared in main.c with the
 * addresses main.c computes. */
long *b_init_addr(void) { return &b_init; }
long *b_zero_addr(void) { return &b_zero; }
