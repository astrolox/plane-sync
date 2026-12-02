package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const staleAfter = 3 * time.Second

// Lock takes .plane/lock and returns the function that releases it. notice
// is called if a stale lock had to be removed.
func Lock(root string, notice func(string)) (release func(), err error) {
	path := filepath.Join(root, Dir, "lock")
	for attempt := 0; ; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, werr := fmt.Fprintf(f, "pid: %d\nstarted: %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				_ = os.Remove(path)
				return nil, fmt.Errorf("writing lock: %w", werr)
			}
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) || attempt >= 3 {
			return nil, fmt.Errorf("taking lock %s: %w", path, err)
		}

		pid, started, err := readLock(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // released just now
		}
		if pid > 0 && alive(pid) {
			since := "an unknown time"
			if !started.IsZero() {
				since = started.Format(time.RFC3339)
			}
			return nil, fmt.Errorf("REFUSED: another plane-sync run (pid %d, started %s) holds the lock; "+
				"if no plane-sync is running, delete %s by hand", pid, since, path)
		}
		if pid <= 0 || started.IsZero() || time.Since(started) <= staleAfter {
			return nil, fmt.Errorf("lock %s exists but is too new or unreadable to be sure it is stale; "+
				"run the command again in a moment (if this persists and no plane-sync is running, delete it by hand)", path)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("removing stale lock: %w", err)
		}
		notice(fmt.Sprintf("removed stale lock left by pid %d (started %s)", pid, started.Format(time.RFC3339)))
	}
}

func readLock(path string) (pid int, started time.Time, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch key {
		case "pid":
			pid, _ = strconv.Atoi(value)
		case "started":
			started, _ = time.Parse(time.RFC3339, value)
		}
	}
	return pid, started, nil
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
