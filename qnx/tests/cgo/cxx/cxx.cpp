#include "cxx.h"

#include <algorithm>
#include <cstring>
#include <mutex>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>

namespace {

struct Ctor {
	int ran;
	Ctor() : ran(1) {}
};
Ctor ctor; // constructed by the start-up code before main

class Counter {
	std::mutex mu;
	long n = 0;

public:
	void add(int d) {
		std::lock_guard<std::mutex> l(mu);
		n += d;
	}
	long get() {
		std::lock_guard<std::mutex> l(mu);
		return n;
	}
};
Counter counter;

} // namespace

extern "C" int cxx_ctor_ran(void) { return ctor.ran; }

// cxx_sorted_words sorts the words of in and writes them, separated by
// spaces, to out (n bytes). It returns the length written.
extern "C" int cxx_sorted_words(const char *in, char *out, int n) {
	std::istringstream s(in);
	std::vector<std::string> w;
	std::string x;
	while (s >> x)
		w.push_back(x);
	std::sort(w.begin(), w.end());
	std::string r;
	for (size_t i = 0; i < w.size(); i++)
		r += (i ? " " : "") + w[i];
	int k = std::min<int>(r.size(), n);
	memcpy(out, r.data(), k);
	return k;
}

extern "C" int cxx_throw_catch(int v) {
	try {
		throw std::runtime_error(std::to_string(v));
	} catch (const std::exception &e) {
		return std::stoi(e.what());
	}
	return -1;
}

extern "C" void cxx_counter_add(int d) { counter.add(d); }
extern "C" long cxx_counter_get(void) { return counter.get(); }
