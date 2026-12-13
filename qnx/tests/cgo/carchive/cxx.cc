// A C++ program that links the Go library golib. It is compiled and linked
// by the C++ driver of the SDP. It checks:
//   - calls from std::thread threads at the same time
//   - a Go call inside a try block, with an exception thrown through
//     C++ frames around it
//   - a std::string made from a string that Go returned
// It prints one line per check and exits with status 1 if a check failed.
#include <cstdio>
#include <cstdlib>
#include <stdexcept>
#include <string>
#include <thread>
#include <vector>

#include "libgolib.h"

static bool failed;

static void check(const char *what, bool ok) {
	std::printf("%s: %s\n", ok ? "ok" : "FAIL", what);
	if (!ok)
		failed = true;
}

static int twice(int x) { return 2 * x; }

static long checked(int n) {
	long r = GoSumCallback(twice, n);
	if (n > 5)
		throw std::runtime_error("too many");
	return r;
}

int main() {
	check("int: GoAddInt(40, 2) == 42", GoAddInt(40, 2) == 42);

	std::vector<std::thread> threads;
	std::vector<long> bad(4, 0);
	for (int t = 0; t < 4; t++)
		threads.emplace_back([t, &bad] {
			for (int i = 0; i < 1000; i++) {
				int n = 1 + (i + t) % 100;
				if (GoWork(t, n) != static_cast<long>(n) * (n + 1) / 2)
					bad[t]++;
			}
		});
	for (auto &th : threads)
		th.join();
	check("4 std::thread threads, 1000 calls each", bad[0] + bad[1] + bad[2] + bad[3] == 0);

	bool caught = false;
	long r = 0;
	try {
		r = checked(5);
		checked(6);
	} catch (const std::runtime_error &e) {
		caught = std::string(e.what()) == "too many";
	}
	check("an exception thrown after a Go call was caught", caught && r == 30);

	char text[] = "c++ on qnx";
	char *up = GoUpper(text);
	std::string s(up ? up : "");
	std::free(up);
	check("std::string from GoUpper is \"C++ ON QNX\"", s == "C++ ON QNX");

	std::printf("%s\n", failed ? "FAIL" : "PASS");
	return failed ? 1 : 0;
}
