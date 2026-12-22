package chat

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the fake claude/codex: with CHAT_FAKE=1 it
// replays a recorded stream instead of running tests.
func TestMain(m *testing.M) {
	if os.Getenv("CHAT_FAKE_CHILD") != "" {
		fakeChild()
		return
	}
	if os.Getenv("CHAT_FAKE") == "1" {
		fakeClient()
		return
	}
	os.Exit(m.Run())
}

func fakeClient() {
	stdin, _ := readAll(os.Stdin)
	if log := os.Getenv("CHAT_FAKE_LOG"); log != "" {
		wd, _ := os.Getwd()
		b, _ := json.Marshal(map[string]any{
			"args": os.Args[1:], "stdin": stdin, "role": os.Getenv("AGENT_KANBAN_ROLE"), "cwd": wd,
			"thinking": os.Getenv("MAX_THINKING_TOKENS"), "ttl": os.Getenv("CLAUDE_CODE_PROMPT_CACHE_TTL"),
			"no_claude_md": os.Getenv("CLAUDE_CODE_DISABLE_CLAUDE_MDS"),
		})
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.Write(append(b, '\n'))
		f.Close()
	}
	if pf := os.Getenv("CHAT_FAKE_HANG"); pf != "" {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "CHAT_FAKE_CHILD="+pf)
		cmd.Start()
		fmt.Println(`{"type":"thread.started","thread_id":"t-hang"}`)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	fx := os.Getenv("CHAT_FAKE_FIXTURE")
	if list := os.Getenv("CHAT_FAKE_FIXTURES"); list != "" {
		// One fixture per invocation, in order; CHAT_FAKE_COUNT counts the calls.
		counter := os.Getenv("CHAT_FAKE_COUNT")
		b, _ := os.ReadFile(counter)
		n, _ := strconv.Atoi(string(b))
		os.WriteFile(counter, []byte(strconv.Itoa(n+1)), 0o644)
		parts := strings.Split(list, string(os.PathListSeparator))
		if n >= len(parts) {
			n = len(parts) - 1
		}
		fx = parts[n]
	}
	if fx != "" {
		b, err := os.ReadFile(fx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(99)
		}
		os.Stdout.Write(b)
	}
	if e := os.Getenv("CHAT_FAKE_STDERR"); e != "" {
		fmt.Fprintln(os.Stderr, e)
	}
	code, _ := strconv.Atoi(os.Getenv("CHAT_FAKE_EXIT"))
	os.Exit(code)
}

// fakeChild beats a heartbeat file until it is killed.
func fakeChild() {
	pf := os.Getenv("CHAT_FAKE_CHILD")
	for {
		os.WriteFile(pf, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
		time.Sleep(50 * time.Millisecond)
	}
}

func readAll(f *os.File) (string, error) {
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String(), nil
		}
	}
}

type call struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
	Role  string   `json:"role"`
	Cwd   string   `json:"cwd"`
	// Thinking and TTL are the child's MAX_THINKING_TOKENS and CLAUDE_CODE_PROMPT_CACHE_TTL.
	Thinking string `json:"thinking"`
	TTL      string `json:"ttl"`
	// NoClaudeMD is CLAUDE_CODE_DISABLE_CLAUDE_MDS.
	NoClaudeMD string `json:"no_claude_md"`
}

func readCalls(t *testing.T, path string) []call {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []call
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c call
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}
