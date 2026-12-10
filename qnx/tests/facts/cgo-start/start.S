/* _start for cgo-start-own (see main.c). It does what rt0_qnx_amd64.s and
 * rt0_qnx_arm64.s do. It calls _init_libc(argc, argv, envp, auxv,
 * exit_func) with the initial stack and the exit function from the
 * loader. Then it calls main and exit. It does not walk the init arrays.
 * before_init_libc (main.c) records what has run before _init_libc is
 * called. */
	.text
	.globl	_start
	.type	_start, %function
_start:
#if defined(__x86_64__)
	xorl	%ebp, %ebp
	movq	%rdx, %r15		/* exit_func from the loader */
	movl	(%rsp), %r12d		/* argc */
	leaq	8(%rsp), %r13		/* argv */
	leaq	8(%r13,%r12,8), %r14	/* envp = &argv[argc+1] */
	movq	%r14, %rbx
1:	cmpq	$0, (%rbx)		/* auxv follows envp's NULL */
	je	2f
	addq	$8, %rbx
	jmp	1b
2:	addq	$8, %rbx
	andq	$-16, %rsp
	call	before_init_libc
	movl	%r12d, %edi		/* _init_libc(argc, argv, envp, auxv, exit_func) */
	movq	%r13, %rsi
	movq	%r14, %rdx
	movq	%rbx, %rcx
	movq	%r15, %r8
	call	_init_libc
	movl	%r12d, %edi
	movq	%r13, %rsi
	movq	%r14, %rdx
	call	main
	movl	%eax, %edi
	call	exit
	hlt
#elif defined(__aarch64__)
	mov	x22, x0			/* exit_func from the loader */
	ldr	w19, [sp]		/* argc */
	add	x20, sp, #8		/* argv */
	add	x21, x20, x19, lsl #3
	add	x21, x21, #8		/* envp = &argv[argc+1] */
	mov	x23, x21
1:	ldr	x16, [x23], #8		/* auxv follows envp's NULL */
	cbnz	x16, 1b
	bl	before_init_libc
	mov	w0, w19			/* _init_libc(argc, argv, envp, auxv, exit_func) */
	mov	x1, x20
	mov	x2, x21
	mov	x3, x23
	mov	x4, x22
	bl	_init_libc
	mov	w0, w19
	mov	x1, x20
	mov	x2, x21
	bl	main
	bl	exit
	brk	#0
#else
#error unsupported architecture
#endif
	.size	_start, . - _start
	.section .note.GNU-stack, "", %progbits
