// log/crash.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package log

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
)

// SystemInfo contains system information for crash reports.
type SystemInfo struct {
	CPUCores    int
	CPUModel    string
	CPUVendor   string
	CPUFlags    []string
	GPUVendor   string
	GPURenderer string
	GPUVersion  string
	AudioDriver string
	GoVersion   string
	OS          string
	Arch        string
}

// SetGPUInfo sets the GPU information for crash reports. This should be
// called after OpenGL is initialized.
func (l *Logger) SetGPUInfo(vendor, renderer, version string) {
	l.mu.Lock()
	l.systemInfo.GPUVendor = vendor
	l.systemInfo.GPURenderer = renderer
	l.systemInfo.GPUVersion = version
	l.mu.Unlock()

	l.Infof("GPU: %s (%s), %s", renderer, vendor, version)
}

// SetAudioDriver records the SDL audio driver in use for crash reports, or
// why audio is unavailable if the audio device couldn't be opened.
func (l *Logger) SetAudioDriver(driver string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.systemInfo.AudioDriver = driver
}

func skipCrashRecovery() bool {
	// Skip recovery when race detector is active - let panics propagate
	// so race conditions are clearly visible with full stack traces.
	if RaceEnabled {
		return true
	}

	// Janky way to check if we're running under the debugger.
	if dlv, ok := os.LookupEnv("_"); ok && strings.HasSuffix(dlv, "/dlv") {
		return true
	}

	return false
}

// CatchAndReportCrash recovers from a panic and reports it.
func (l *Logger) CatchAndReportCrash() any {
	if skipCrashRecovery() {
		return nil
	}

	err := recover()
	if err != nil {
		l.ReportCrash(err)
	}

	return err
}

// CatchAndReportCrashWithError recovers from a panic, reports it, and stores
// an error in *err so that an RPC handler does not return a nil error with a
// zero-valued reply.
func (l *Logger) CatchAndReportCrashWithError(err *error) {
	if skipCrashRecovery() {
		return
	}

	if r := recover(); r != nil {
		l.ReportCrash(r)
		*err = fmt.Errorf("internal server error: %v", r)
	}
}

// ReportCrash prints a report of a crash and saves it in the log directory. It
// is not sent anywhere.
func (l *Logger) ReportCrash(err any) {
	l.Errorf("Crashed: %v", err)

	now := time.Now()

	l.mu.Lock()
	sysInfo := l.systemInfo
	l.mu.Unlock()

	// Format the report information
	var report strings.Builder
	report.WriteString(fmt.Sprintf("Crashed: %v\n", err))
	report.WriteString(fmt.Sprintf("Time: %s\n\n", now.Format(time.RFC3339)))

	report.WriteString("== System Info ==\n")
	report.WriteString(fmt.Sprintf("CPU: %s (%d cores)\n", sysInfo.CPUModel, sysInfo.CPUCores))
	report.WriteString(fmt.Sprintf("CPU Vendor: %s\n", sysInfo.CPUVendor))
	// Include just a few key CPU flags that are relevant for debugging
	relevantFlags := filterRelevantCPUFlags(sysInfo.CPUFlags)
	if len(relevantFlags) > 0 {
		report.WriteString(fmt.Sprintf("CPU Flags: %s\n", strings.Join(relevantFlags, ", ")))
	}
	if sysInfo.GPURenderer != "" {
		report.WriteString(fmt.Sprintf("GPU: %s (%s)\n", sysInfo.GPURenderer, sysInfo.GPUVendor))
		report.WriteString(fmt.Sprintf("GPU Version: %s\n", sysInfo.GPUVersion))
	}
	if sysInfo.AudioDriver != "" {
		report.WriteString(fmt.Sprintf("Audio: %s\n", sysInfo.AudioDriver))
	}
	report.WriteString(fmt.Sprintf("Go: %s\n", sysInfo.GoVersion))
	report.WriteString(fmt.Sprintf("OS/Arch: %s/%s\n\n", sysInfo.OS, sysInfo.Arch))

	report.WriteString(buildInfoReport())
	report.WriteString("\n== Stack Trace ==\n")
	report.WriteString(string(debug.Stack()))

	// Print it to stdout
	fmt.Println(report.String())

	// File names can't have colons on Windows.
	fn := filepath.Join(l.LogDir, "crash-"+now.Format("2006-01-02T15-04-05")+".txt")
	if err := os.WriteFile(fn, []byte(report.String()), 0o600); err != nil {
		l.Errorf("Unable to save the crash report: %v", err)
	}
}

// filterRelevantCPUFlags returns a subset of CPU flags that are relevant for debugging.
func filterRelevantCPUFlags(flags []string) []string {
	relevant := []string{"avx", "avx2", "avx512f", "sse4_1", "sse4_2", "sse4a", "ssse3", "fma"}
	var result []string
	for _, flag := range flags {
		if slices.Contains(relevant, flag) {
			result = append(result, flag)
		}
	}
	return result
}

// Shared state for the platform-specific stderr redirect (currently
// only implemented on Windows; see crash_stderr_windows.go) and for
// the cross-platform cleanup on startup (crash_stderr_cleanup.go).
// Declared here so non-Windows builds still compile the cleanup code.
var (
	currentCrashStderrMu sync.Mutex
	currentCrashStderrFn string
)

// NewWithStderrCapture returns a client logger for a GUI program. On
// Windows, where those are linked without a console, it first redirects
// stderr into a crash-stderr file in the log directory unless stderr
// already goes to a console. The Go runtime's dump for a fatal error, which
// skips deferred crash handlers, then lands in that file. The redirect has to come first because the logger captures
// os.Stderr when it is created.
func NewWithStderrCapture(level, dir string) *Logger {
	dir = DefaultLogDir(false /* not server mode */, dir)
	fn := redirectStderrToCrashFile(dir)
	l := New(false /* not server mode */, level, dir)
	if fn != "" {
		l.Infof("Redirected stderr to %s", fn)
	}
	return l
}

// buildInfoReport returns the "== Build Info ==" block naming the program
// and build that is running. Crash reports for a fatal caught via stderr
// redirection share a log directory with those of other programs, so the stderr file records this itself rather
// than leaving the reader to infer it from paths in the traceback.
func buildInfoReport() string {
	var b strings.Builder
	b.WriteString("== Build Info ==\n")
	if bi, ok := debug.ReadBuildInfo(); ok {
		b.WriteString("path: " + bi.Path + "\n")
		for _, setting := range bi.Settings {
			b.WriteString(setting.Key + ": " + setting.Value + "\n")
		}
	}
	return b.String()
}
