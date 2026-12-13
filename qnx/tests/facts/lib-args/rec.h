/* What an init-array function of lib-args saw (see main.c). */
struct rec {
	int ran;         /* times the function ran */
	int argc;        /* _argc */
	char **argv;     /* _argv */
	char **env;      /* environ */
	void *auxv;      /* _auxv */
	void *dl_argc;   /* dlsym(RTLD_DEFAULT, "_argc") */
	void *dl_argv;   /* dlsym(RTLD_DEFAULT, "_argv") */
	void *own_argc;  /* &_argc as the function's own code resolves it */
	void *own_argv;  /* &_argv */
};
