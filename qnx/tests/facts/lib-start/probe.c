/* A thread-local variable of a library of lib-start that is reached with
 * the general-dynamic access, the default of -fPIC and the access that
 * works in a library loaded with dlopen. lib.c has the variable that is
 * reached with the initial-exec access. */
#include "rec.h"

__thread long GDVAR = GD_VALUE;

long GDREAD(void) { return GDVAR; }
