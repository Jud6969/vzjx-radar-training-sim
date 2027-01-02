// log/crash_stderr_cleanup.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package log

import (
	"os"
	"path/filepath"
	"strings"
)

// CleanUpCrashStderrFiles deletes the crash-stderr-*.txt files that prior runs
// left in LogDir unless they have the dump of a crash, which stays there for
// the user to look at or send to someone. Without one, a file has only
// warnings that are also in the log.
func (l *Logger) CleanUpCrashStderrFiles() {
	if l == nil || l.LogDir == "" {
		return
	}
	matches, err := filepath.Glob(filepath.Join(l.LogDir, "crash-stderr-*.txt"))
	if err != nil {
		return
	}

	currentCrashStderrMu.Lock()
	currentFn := currentCrashStderrFn
	currentCrashStderrMu.Unlock()

	for _, fn := range matches {
		if fn == currentFn {
			continue
		}
		if hasRuntimeFatalMarker(fn) {
			l.Infof("%s: a prior run crashed", fn)
		} else {
			_ = os.Remove(fn)
		}
	}
}

// runtimeFatalMarkers are substrings the Go runtime (or Windows SEH for
// cgo crashes) writes to fd 2 / STD_ERROR_HANDLE when killing the
// process. Anything else in the capture — slog text output, scenario
// validation dumps, our own fmt.Fprintf(os.Stderr, ...) — is session
// noise and shouldn't be reported as a crash.
var runtimeFatalMarkers = []string{
	"panic:",                // runtime/panic.go gopanic, etc.
	"fatal error:",          // runtime fatalthrow
	"runtime error:",        // runtime error wrappers
	"signal arrived during", // cgo signal during external code execution
	"Exception 0x",          // Windows SEH dumps
}

// hasRuntimeFatalMarker reports whether the given capture file contains
// any sign of a real runtime fatal. Reads at most 256 KiB — capture
// files are small and the markers always appear at the start of the
// runtime's dump.
func hasRuntimeFatalMarker(fn string) bool {
	f, err := os.Open(fn)
	if err != nil {
		return false
	}
	defer f.Close()

	buf := make([]byte, 256*1024)
	n, _ := f.Read(buf)
	body := string(buf[:n])
	for _, m := range runtimeFatalMarkers {
		if strings.Contains(body, m) {
			return true
		}
	}
	return false
}
