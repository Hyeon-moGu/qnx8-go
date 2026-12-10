#ifndef SIG_H
#define SIG_H

#include <signal.h>
#include <stdint.h>

// What a C thread made by cthr_new does, one command at a time.
enum {
	OP_GO = 1,   // call the exported Go function goCallback(id, arg)
	OP_TOUCH,    // write to the trap page (touch_trap) from C
	OP_ALT,      // record the thread's alternate signal stack in alt
	OP_DROPALT,  // disable its own alternate stack and make it PROT_NONE
	OP_SEGV,     // write through a null pointer
	OP_SPIN,     // spin in C until cthr_release
	OP_EXIT,     // return from the thread function
};

struct altinfo {
	int flags;    // ss_flags of sigaltstack(NULL, &old)
	uintptr_t sp; // ss_sp
	size_t size;  // ss_size
};

// What a C thread's waits for commands returned, and its state.
struct waitinfo {
	int posts;      // commands posted to it (cthr_post)
	int taken;      // sem_wait calls that returned 0
	int eintr;      // sem_wait calls that returned -1 with EINTR
	int other;      // sem_wait calls that returned -1 with another errno
	int last_r;     // the last sem_wait result other than 0
	int last_errno; // and its errno
	int kill_state; // its state (STATE_*) at the last cthr_kill or cthr_note
	int state;      // its state now
};

int cthr_new(int ownstack);
void cthr_waitinfo(int id, struct waitinfo *w);
int thread_state(unsigned tid);
int cthr_blocked(int id);
void cthr_note(int id);
int cthr_post(int id, int op, int arg);
int cthr_wait(int id);
int cthr_do(int id, int op, int arg);
unsigned cthr_tid(int id);
int cthr_eintr(int id);
int cthr_result(int id);
struct altinfo cthr_alt(int id);
uintptr_t cthr_ownstack(int id);
int cthr_join(int id);
int cthr_kill(int id, int sig);
void cthr_release(int id);
void cthr_mark(int id);
int cthr_marked(int id);

int touch_trap(void);
void get_alt(struct altinfo *a);
int raise_here(int sig);
int usr2_is_ctor(void);
int kill_process(int sig);
unsigned self_tid(void);
void segv_here(void);
void no_core(void);

extern int ctor_installed;
extern volatile int usr2_count;
extern volatile unsigned usr2_tid;
extern volatile int segv_count;
extern volatile unsigned segv_tid;

int install_later(void);
int restore_go_segv(void);
extern volatile int later_count, later_onstack, later_chained;
extern volatile unsigned later_tid;

#endif
