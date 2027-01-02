// log/crash_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package log

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatchAndReportCrashWithError(t *testing.T) {
	if RaceEnabled {
		t.Skip("crash recovery is disabled under -race")
	}

	l := New(false, "error", t.TempDir())

	runPanic := func() (err error) {
		defer l.CatchAndReportCrashWithError(&err)
		panic("boom")
	}
	if err := runPanic(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("got %v, want error containing %q", err, "boom")
	}

	want := errors.New("normal error")
	runNormal := func() (err error) {
		defer l.CatchAndReportCrashWithError(&err)
		return want
	}
	if err := runNormal(); !errors.Is(err, want) {
		t.Errorf("got %v, want %v", err, want)
	}
}

// The report in the log directory is the only one there is.
func TestReportCrashSavesFile(t *testing.T) {
	l := New(false, "error", t.TempDir())
	l.ReportCrash("boom")

	files, _ := filepath.Glob(filepath.Join(l.LogDir, "crash-*.txt"))
	if len(files) != 1 {
		t.Fatalf("crash files: %v, want one", files)
	}
	if b, err := os.ReadFile(files[0]); err != nil || !strings.Contains(string(b), "Crashed: boom") {
		t.Errorf("crash file has %q (%v)", b, err)
	}
}
