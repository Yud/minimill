package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"
)

// The log file keeps up to logKeep older files, each up to logMaxSize bytes.
const (
	logMaxSize = 5 << 20
	logKeep    = 3
)

// logPath is where `minimill start` writes its log.
func logPath(dir string) string { return filepath.Join(dir, "logs", "minimill.log") }

// logFile is a file that only you can read. When a write would pass max
// bytes, it moves the file to .1 (and .1 to .2, up to keep files) and starts
// a new one.
type logFile struct {
	mu        sync.Mutex
	path      string
	max, keep int
	f         *os.File
	size      int64
}

func openLogFile(path string, max, keep int) (*logFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &logFile{path: path, max: max, keep: keep}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *logFile) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600) // a file made with another umask
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, info.Size()
	return nil
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > int64(l.max) {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *logFile) rotate() error {
	l.f.Close()
	for i := l.keep; i >= 1; i-- {
		from := l.path
		if i > 1 {
			from = fmt.Sprintf("%s.%d", l.path, i-1)
		}
		if err := os.Rename(from, fmt.Sprintf("%s.%d", l.path, i)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return l.open()
}

func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

// teeLog opens the log file in dir. It returns a writer for the logger (the
// terminal and the file) and a close function. A crash (a Go panic) is
// written to the file too. Messages for the person at the terminal, such as
// the GUI link, which holds a login token, must go to stderr alone.
// If the file can't be opened, the log stays on the terminal.
func teeLog(dir string, stderr io.Writer) (io.Writer, func()) {
	lf, err := openLogFile(logPath(dir), logMaxSize, logKeep)
	if err != nil {
		fmt.Fprintf(stderr, "Can't write the log file: %v\n", err)
		return stderr, func() {}
	}
	if err := debug.SetCrashOutput(lf.f, debug.CrashOptions{}); err != nil {
		fmt.Fprintf(stderr, "Can't write crashes to the log file: %v\n", err)
	}
	fmt.Fprintf(lf, "---- minimill start %s ----\n", time.Now().Format(time.RFC3339))
	return io.MultiWriter(stderr, lf), func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		lf.Close()
	}
}

// logsCmd runs `minimill logs [-f]`: prints the log file, and with -f keeps
// printing what is added, until interrupted. It needs no daemon.
func logsCmd(ctx context.Context, args []string, stdout io.Writer) error {
	fl := flag.NewFlagSet("logs", flag.ContinueOnError)
	follow := fl.Bool("f", false, "keep printing new lines")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("`minimill logs` takes no arguments, but got %q", fl.Arg(0))
	}
	dir, err := minimillDir()
	if err != nil {
		return err
	}
	f, err := os.Open(logPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no log yet: %s appears when `minimill start` runs", logPath(dir))
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		if _, err := io.Copy(stdout, r); err != nil {
			return err
		}
		if !*follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		// The file was rotated: follow the new one.
		if cur, err := os.Stat(logPath(dir)); err == nil {
			if old, err := f.Stat(); err == nil && !os.SameFile(cur, old) {
				f.Close()
				if f, err = os.Open(logPath(dir)); err != nil {
					return err
				}
				r = bufio.NewReader(f)
			}
		}
	}
}
