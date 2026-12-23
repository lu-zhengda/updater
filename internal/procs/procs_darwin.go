package procs

/*
#include <libproc.h>
#include <stdlib.h>
#include <string.h>

static int inBundle(int pid, const char *bundle) {
	char exe[PROC_PIDPATHINFO_MAXSIZE];
	size_t n = strlen(bundle);
	return proc_pidpath(pid, exe, sizeof(exe)) > 0 &&
		strncmp(exe, bundle, n) == 0 && exe[n] == '/';
}

static int bundlePID(const char *bundle) {
	int n = proc_listallpids(NULL, 0);
	if (n <= 0) return -1;
	int cap = n + 128;
	pid_t *pids = calloc(cap, sizeof(pid_t));
	if (!pids) return -1;
	n = proc_listallpids(pids, cap * sizeof(pid_t));
	int found = (n <= 0 || n >= cap) ? -1 : 0;
	for (int i = 0; i < n && i < cap; ++i) {
		if (pids[i] > 0 && inBundle(pids[i], bundle)) {
			found = pids[i];
			break;
		}
	}
	free(pids);
	return found;
}
*/
import "C"

import (
	"path/filepath"
	"unsafe"
)

// InBundle returns the ID of a process running from the app bundle at path, 0
// when there is none, and -1 when it cannot tell. A positive pid limits the
// search to that process.
func InBundle(path string, pid int) int {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return -1
	}
	bundle := C.CString(resolved)
	defer C.free(unsafe.Pointer(bundle))
	if pid > 0 {
		if C.inBundle(C.int(pid), bundle) != 0 {
			return pid
		}
		return 0
	}
	return int(C.bundlePID(bundle))
}
