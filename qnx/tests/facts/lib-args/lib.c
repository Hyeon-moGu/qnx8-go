/* Init-array function of lib-args (see main.c). The file is compiled three
 * times: into the executable, into a shared library that the executable
 * links, and into a shared library that main.c loads with dlopen. NAME is
 * the name of the record that the function fills. */
#include <dlfcn.h>
#include <sys/auxv.h>

#include "rec.h"

extern int _argc;
extern char **_argv;
extern char **environ;

struct rec NAME;

__attribute__((constructor)) static void ctor(void) {
	NAME.ran++;
	NAME.argc = _argc;
	NAME.argv = _argv;
	NAME.env = environ;
	NAME.auxv = _auxv;
	NAME.dl_argc = dlsym(RTLD_DEFAULT, "_argc");
	NAME.dl_argv = dlsym(RTLD_DEFAULT, "_argv");
	NAME.own_argc = &_argc;
	NAME.own_argv = &_argv;
}
