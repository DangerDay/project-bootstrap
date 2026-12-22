package prebuilt

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func packed(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write([]byte(s))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func sums(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	for name, body := range files {
		b.WriteString(hashOf([]byte(body)) + "  " + name + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, SumsFile), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEnsureFetchesOnlyWhatIsMissingOrStale(t *testing.T) {
	dir := sums(t, map[string]string{"a": "A", "b": "B", "c.exe": "C"})
	os.WriteFile(filepath.Join(dir, "a"), []byte("A"), 0o755)
	os.WriteFile(filepath.Join(dir, "b"), []byte("from an older release"), 0o755)
	asked := make(chan string, 9)
	fetch := func(asset string) ([]byte, error) {
		asked <- asset
		return packed(t, strings.ToUpper(asset[:1])), nil
	}
	if err := Ensure(dir, fetch, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 {
		t.Fatalf("fetched %d assets, want 2 (b and c.exe)", len(asked))
	}
	if left, err := Missing(dir); err != nil || len(left) != 0 {
		t.Fatalf("still missing %v, %v", left, err)
	}
	if err := Ensure(dir, func(string) ([]byte, error) { return nil, errors.New("asked again") }, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureRefusesAMismatchAndKeepsWhatWasThere(t *testing.T) {
	dir := sums(t, map[string]string{"a": "A"})
	os.WriteFile(filepath.Join(dir, "a"), []byte("old"), 0o755)
	err := Ensure(dir, func(string) ([]byte, error) { return packed(t, "tampered"), nil }, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a")); string(got) != "old" {
		t.Fatalf("a is now %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("left %d files behind, want 2", len(entries))
	}
}

func TestSumsRejectPathsAndJunk(t *testing.T) {
	for _, name := range []string{"../a", "x/y", `x\y`, ".hidden", ""} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, SumsFile), []byte(hashOf(nil)+"  "+name+"\n"), 0o644)
		if _, err := ReadSums(dir); err == nil {
			t.Errorf("accepted the name %q", name)
		}
	}
}

func TestDownloadNeedsStatusOK(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("body"))
	}))
	defer s.Close()
	if b, err := download(s.Client(), s.URL+"/ok"); err != nil || string(b) != "body" {
		t.Fatalf("%q, %v", b, err)
	}
	if _, err := download(s.Client(), s.URL+"/gone"); err == nil {
		t.Fatal("a 404 page was taken as the asset")
	}
}

func TestReleaseAddressMustBeGitHub(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://github.com/o/r/releases/download/tools-0123456789ab\n": true,
		"http://github.com/o/r/releases/download/x":                     false,
		"https://example.com/o/r/releases/download/x":                   false,
	} {
		repo := t.TempDir()
		os.Mkdir(filepath.Join(repo, "bin"), 0o755)
		os.WriteFile(filepath.Join(repo, "bin", "RELEASE"), []byte(url), 0o644)
		if _, err := Release(repo); (err == nil) != ok {
			t.Errorf("%q: err = %v", url, err)
		}
	}
}
