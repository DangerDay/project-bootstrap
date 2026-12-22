package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// writeFileAtomic replaces path with data: a temp file in the same folder, fsync, rename.
// Windows refuses the rename while another process has the target open without delete
// sharing (an editor, an indexer, antivirus), so the rename is retried for about a second.
func writeFileAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	var last error
	for i := 0; i < 20; i++ {
		if last = os.Rename(tmp, path); last == nil {
			ok = true
			return nil
		}
		time.Sleep(time.Duration(5*(i+1)) * time.Millisecond)
	}
	return fmt.Errorf("replacing %s: %w", path, last)
}

// readFile reads path, retrying briefly when Windows reports it busy. A missing file is
// returned as fs.ErrNotExist at once.
func readFile(path string) ([]byte, error) {
	var last error
	for i := 0; i < 10; i++ {
		data, err := os.ReadFile(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return data, err
		}
		if info, serr := os.Stat(path); serr == nil && info.IsDir() {
			return nil, err
		}
		last = err
		time.Sleep(time.Duration(5*(i+1)) * time.Millisecond)
	}
	return nil, last
}

// removeFile deletes path; a file that is already gone is not an error.
func removeFile(path string) error {
	var last error
	for i := 0; i < 10; i++ {
		err := os.Remove(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		last = err
		time.Sleep(time.Duration(5*(i+1)) * time.Millisecond)
	}
	return last
}

// fileLock is an OS advisory lock on one file, released by the OS if the process dies.
type fileLock struct {
	f    *os.File
	path string
}

// lockFile takes the exclusive lock on path, polling with backoff until timeout. The lock file
// is created if needed.
func lockFile(path string, timeout time.Duration) (release func(), err error) {
	release, ok, err := tryLockFile(path, timeout)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errorf(CodeLockTimeout,
			"the board is busy (waited %s for %s); try again", timeout.Round(time.Millisecond), filepath.Base(path))
	}
	return release, nil
}

// tryLockFile is lockFile reporting a timeout as ok=false instead of an error. A zero timeout
// tries once.
func tryLockFile(path string, timeout time.Duration) (release func(), ok bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, err
	}
	l := &fileLock{f: f, path: path}
	deadline := time.Now().Add(timeout)
	wait := 2 * time.Millisecond
	for {
		got, err := osTryLock(l)
		if err != nil {
			f.Close()
			return nil, false, fmt.Errorf("locking %s: %w", path, err)
		}
		if got {
			return func() {
				osUnlock(l)
				l.f.Close()
			}, true, nil
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, false, nil
		}
		time.Sleep(wait)
		if wait *= 2; wait > 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
	}
}
