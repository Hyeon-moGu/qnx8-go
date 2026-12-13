package main

/*
typedef int (*golib_intfn)(int);

// A thread-local variable of C with initial data. In the thread-local
// segment of the library it comes before the slot of g.
static __thread char golib_tls[32] = {1};

// A file with exported functions cannot define C functions, so the call
// through the function pointer is here.
static int call_intfn(golib_intfn f, int x) {
	golib_tls[1]++;
	return f(x);
}
*/
import "C"

func callIntfn(f C.golib_intfn, x C.int) C.int {
	return C.call_intfn(f, x)
}
