// Package prebuilt fetches the binaries a checkout does not carry. Git holds each bin/ folder's
// SHA256SUMS; the binaries themselves are assets of the GitHub release named in bin/RELEASE.
// Whatever a binary's source (already there, downloaded, or built here), it is used only when
// its hash is the one in SHA256SUMS.
package prebuilt

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// SumsFile lists a bin/ folder's binaries as "<sha256>  <name>" lines.
const SumsFile = "SHA256SUMS"

// maxBinary bounds one unpacked binary, so a bad download cannot fill the disk.
const maxBinary = 200 << 20

var sumLine = regexp.MustCompile(`^([0-9a-f]{64})  ([A-Za-z0-9][A-Za-z0-9._-]*)$`)

// Sum is one line of SHA256SUMS.
type Sum struct{ Hash, Name string }

// Fetcher gets one release asset by name. Tests replace it.
type Fetcher func(asset string) ([]byte, error)

// ReadSums parses dir's SHA256SUMS. A missing file is an empty list: that folder has no
// prebuilt binaries.
func ReadSums(dir string) ([]Sum, error) {
	raw, err := os.ReadFile(filepath.Join(dir, SumsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sums []Sum
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		m := sumLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%s: not a checksum line: %q", filepath.Join(dir, SumsFile), line)
		}
		sums = append(sums, Sum{m[1], m[2]})
	}
	return sums, nil
}

// Missing returns the binaries of dir that are absent or are not the ones SHA256SUMS lists.
func Missing(dir string) ([]Sum, error) {
	sums, err := ReadSums(dir)
	if err != nil {
		return nil, err
	}
	var missing []Sum
	for _, s := range sums {
		data, err := os.ReadFile(filepath.Join(dir, s.Name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err != nil || hashOf(data) != s.Hash {
			missing = append(missing, s)
		}
	}
	return missing, nil
}

// Ensure makes every binary in dir's SHA256SUMS present and correct, fetching what is not.
// Nothing is written unless its hash matches.
func Ensure(dir string, fetch Fetcher, out io.Writer) error {
	missing, err := Missing(dir)
	if err != nil || len(missing) == 0 {
		return err
	}
	fmt.Fprintf(out, "FETCH %d prebuilt binaries for %s\n", len(missing), dir)
	errs := make([]error, len(missing))
	slots := make(chan struct{}, 4)
	var wait sync.WaitGroup
	for i, s := range missing {
		wait.Add(1)
		go func() {
			defer wait.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = get(dir, s, fetch)
		}()
	}
	wait.Wait()
	return errors.Join(errs...)
}

func get(dir string, s Sum, fetch Fetcher) error {
	packed, err := fetch(s.Name + ".gz")
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	unzip, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	data, err := io.ReadAll(io.LimitReader(unzip, maxBinary+1))
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	if got := hashOf(data); got != s.Hash {
		return fmt.Errorf("%s: checksum mismatch: %s lists %s, the download is %s; nothing was installed", s.Name, SumsFile, s.Hash, got)
	}
	return place(filepath.Join(dir, s.Name), data)
}

// place writes through a temporary file, so an interrupted run leaves no partial binary.
func place(target string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".fetch-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	mode := fs.FileMode(0o755)
	if strings.HasSuffix(target, ".exe") {
		mode = 0o644
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var releaseURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9._-]+/[A-Za-z0-9._-]+)/releases/download/([A-Za-z0-9._-]+)$`)

// Release returns the Fetcher for the release repo's bin/RELEASE names: a plain download, then
// the GitHub CLI when it is installed, which can read a private repository.
func Release(repo string) (Fetcher, error) {
	raw, err := os.ReadFile(filepath.Join(repo, "bin", "RELEASE"))
	if err != nil {
		return nil, err
	}
	url := strings.TrimSpace(string(raw))
	m := releaseURL.FindStringSubmatch(url)
	if m == nil {
		return nil, fmt.Errorf("bin/RELEASE is not a GitHub release download address: %q", url)
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	return func(asset string) ([]byte, error) {
		data, err := download(client, url+"/"+asset)
		if err == nil {
			return data, nil
		}
		gh, lookErr := exec.LookPath("gh")
		if lookErr != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		data, ghErr := exec.CommandContext(ctx, gh, "release", "download", m[2], "-R", m[1], "-p", asset, "-O", "-").Output()
		if ghErr != nil {
			return nil, fmt.Errorf("%w (and gh release download failed: %v)", err, ghErr)
		}
		return data, nil
	}, nil
}

func download(client *http.Client, url string) ([]byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBinary+1))
	if err == nil && len(data) > maxBinary {
		err = fmt.Errorf("%s: larger than any binary it could be", url)
	}
	return data, err
}
