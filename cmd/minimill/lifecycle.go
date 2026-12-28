package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// startCmd runs `minimill start`: the daemon, in the foreground, until
// interrupted. It opens the GUI once it listens. If Minimill is already
// running, it asks whether to stop that one first.
func startCmd(args []string, stdin io.Reader, stderr io.Writer) error {
	fl := flag.NewFlagSet("start", flag.ContinueOnError)
	fl.SetOutput(stderr)
	addr := fl.String("addr", defaultAddr, "address to listen on; localhost only")
	noUI := fl.Bool("no-ui", false, "don't open the GUI in your browser")
	replace := fl.Bool("replace", false, "stop a Minimill that's already running, without asking")
	if err := fl.Parse(args); err != nil {
		return err
	}
	dir, err := minimillDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if info, running := runningDaemon(dir); running {
		if !*replace {
			if !interactive(stdin) {
				return fmt.Errorf("%s: stop it with `minimill stop`, or start with --replace", describe(info))
			}
			if !confirm(stdin, stderr, describe(info)+"\n"+inProgress(info)+"Stop it and start this one? [y/N] ") {
				fmt.Fprintln(stderr, "Left it running.")
				if !*noUI {
					openGUI(info, stderr)
				}
				return nil
			}
		}
		if err := stopDaemon(dir, info, stderr); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logOut, closeLog := teeLog(dir, stderr)
	defer closeLog()
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	return runDaemon(ctx, *addr, logger, stderr, func(info daemonInfo) {
		if !*noUI {
			openGUI(info, stderr)
		}
	})
}

// stopCmd runs `minimill stop`.
func stopCmd(stdout io.Writer) error {
	dir, err := minimillDir()
	if err != nil {
		return err
	}
	info, running := runningDaemon(dir)
	if !running {
		fmt.Fprintln(stdout, "Minimill isn't running.")
		return nil
	}
	fmt.Fprint(stdout, inProgress(info))
	return stopDaemon(dir, info, stdout)
}

// runningDaemon reports whether a daemon holds the lock, and what it wrote
// about itself.
func runningDaemon(dir string) (daemonInfo, bool) {
	unlock, err := lockDaemon(dir)
	if err == nil {
		unlock()
		return daemonInfo{}, false
	}
	info, _ := readInfo(dir)
	return info, true
}

func describe(info daemonInfo) string {
	if info.PID == 0 {
		return "Minimill is already running"
	}
	s := fmt.Sprintf("Minimill is already running (pid %d", info.PID)
	if !info.StartedAt.IsZero() {
		s += ", started " + info.StartedAt.Local().Format("Jan 2 15:04")
	}
	if info.Version != "" {
		s += ", version " + info.Version
	}
	return s + ", " + info.URL + ")"
}

// inProgress warns about runs that stopping would cut off, as far as the
// running daemon can tell.
func inProgress(info daemonInfo) string {
	if info.URL == "" {
		return ""
	}
	req, err := http.NewRequest(http.MethodGet, info.URL+"/api/runs?limit=500", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var runs []struct{ Status string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&runs) != nil {
		return ""
	}
	active, waiting := 0, 0
	for _, r := range runs {
		switch r.Status {
		case "running", "queued":
			active++
		case "waiting":
			waiting++
		}
	}
	var b strings.Builder
	if active > 0 {
		fmt.Fprintf(&b, "%d run(s) in progress: the step running now is cut off, and waits for you as interrupted when Minimill starts again.\n", active)
	}
	if waiting > 0 {
		fmt.Fprintf(&b, "%d run(s) waiting for you: they keep waiting, and your answers still reach them.\n", waiting)
	}
	return b.String()
}

// interactive reports whether stdin is a terminal to ask a question in
// (not /dev/null, which is a character device too).
func interactive(stdin io.Reader) bool {
	f, ok := stdin.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// confirm asks a yes/no question; anything but y or yes is no.
func confirm(in io.Reader, out io.Writer, question string) bool {
	fmt.Fprint(out, question)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// stopDaemon asks the daemon to stop, as Ctrl-C does, and waits until it
// has let go of its lock.
func stopDaemon(dir string, info daemonInfo, out io.Writer) error {
	if info.PID <= 0 {
		return errors.New("Minimill is running, but its daemon.json is missing: stop it by hand")
	}
	fmt.Fprintf(out, "Stopping Minimill (pid %d)…\n", info.PID)
	if err := syscall.Kill(info.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stopping pid %d: %w", info.PID, err)
	}
	// Steps get 10 seconds to stop, live streams and requests 5 more.
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if _, running := runningDaemon(dir); !running {
			fmt.Fprintln(out, "Stopped.")
			return nil
		}
	}
	return fmt.Errorf("pid %d didn't stop within 30 seconds; its log may say why (lock: %s)", info.PID, filepath.Join(dir, "daemon.lock"))
}
