// Thread-local variables of the second C object of the tlsvar program.

#include "tls.h"

__thread long tv2_init = 0x2222222222222222;
__thread int tv2_zero[TV2_ZERO_LEN];
