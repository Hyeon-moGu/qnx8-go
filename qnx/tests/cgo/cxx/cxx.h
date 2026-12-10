#include <stdlib.h>

#ifdef __cplusplus
extern "C" {
#endif

int cxx_ctor_ran(void);
int cxx_sorted_words(const char *in, char *out, int n);
int cxx_throw_catch(int v);
void cxx_counter_add(int d);
long cxx_counter_get(void);

#ifdef __cplusplus
}
#endif
