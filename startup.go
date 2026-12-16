package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Normal Explorer launches need diagnostics too: an environment variable
// cannot be enabled retroactively after an intermittent slow startup.
// Keep only startup events in automatic logs, bounded to 20 small files.
//
// Lines are stamped where they happen and written by a goroutine of their
// own: making the directory, trimming old logs and opening the file took
// 25–40ms of every start when it was done on the way to the first frame.
var startupLog struct {
	once      sync.Once
	automatic bool
	name      string
	ch        chan logMsg
}

// logMsg is a line for the file, or with ack a request to say when every
// line before it is written.
type logMsg struct {
	line string
	ack  chan struct{}
}

const logLimit = 64 * 1024

func startLogger() {
	startupLog.name = os.Getenv("CUPBOX_LOG")
	startupLog.automatic = startupLog.name == ""
	startupLog.ch = make(chan logMsg, 512)
	go writeLog(startupLog.name, startupLog.automatic, startupLog.ch)
}

// writeLog opens the log and writes what comes, until the process ends.
func writeLog(name string, automatic bool, ch chan logMsg) {
	if name == "" {
		if root, err := os.UserCacheDir(); err == nil {
			dir := filepath.Join(root, "Cupbox", "logs")
			if os.MkdirAll(dir, 0o755) == nil {
				trimStartupLogs(dir)
				name = filepath.Join(dir, fmt.Sprintf("startup-%s-%d.log", time.Now().Format("20060102-150405.000"), os.Getpid()))
			}
		}
	}
	var f *os.File
	if name != "" {
		f, _ = os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	}
	written := 0
	for m := range ch {
		if m.ack != nil {
			close(m.ack)
			continue
		}
		if f == nil || automatic && written >= logLimit {
			continue
		}
		n, _ := f.WriteString(m.line)
		written += n
	}
}

func logf_(format string, a ...any) {
	startupLog.once.Do(startLogger)
	if startupLog.automatic && !strings.HasPrefix(format, "startup:") && !strings.HasPrefix(format, "fatal:") &&
		!strings.HasPrefix(format, "no audio:") && !strings.HasPrefix(format, "hw:") {
		return
	}
	line := fmt.Sprintf("%s +%v %s\n", time.Now().Format(time.RFC3339Nano), time.Since(t0), fmt.Sprintf(format, a...))
	select {
	case startupLog.ch <- logMsg{line: line}:
	default: // a full queue drops the line rather than stall the picture
	}
}

// flushLog waits a moment for the lines logged so far to reach the file,
// before the process exits.
func flushLog() {
	startupLog.once.Do(startLogger)
	ack := make(chan struct{})
	select {
	case startupLog.ch <- logMsg{ack: ack}:
	case <-time.After(200 * time.Millisecond):
		return
	}
	select {
	case <-ack:
	case <-time.After(500 * time.Millisecond):
	}
}

// exit ends the process with code, after the log is written.
func exit(code int) {
	flushLog()
	os.Exit(code)
}

func trimStartupLogs(dir string) {
	entries, _ := os.ReadDir(dir) // sorted by filename (timestamp first)
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "startup-") && strings.HasSuffix(entry.Name(), ".log") {
			names = append(names, entry.Name())
		}
	}
	for len(names) >= 20 {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

func logStartupProcess(entered time.Time) {
	exe, _ := os.Executable()
	logf_("startup: executable=%q pid=%d", exe, os.Getpid())
	var created, exited, kernel, user syscall.Filetime
	ok, _, _ := procGetProcessTimes.Call(^uintptr(0), uintptr(unsafe.Pointer(&created)), uintptr(unsafe.Pointer(&exited)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if ok != 0 {
		birth := time.Unix(0, created.Nanoseconds())
		logf_("startup: OS process created at %s; process-to-main-entry=%v (loader/runtime/Go initialization)", birth.Format(time.RFC3339Nano), entered.Sub(birth))
	}
}
