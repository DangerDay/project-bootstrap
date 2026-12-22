package store

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Resolve finds the live board from start, a working folder that may be inside an agent's
// worktree (CONTRACT.md section 2.1). It returns the project folder holding .agent-kanban/.
// AGENT_KANBAN_ROOT, when set, wins.
func Resolve(start string) (string, error) {
	return resolve(start, os.Getenv("AGENT_KANBAN_ROOT"))
}

func resolve(start, override string) (string, error) {
	if override != "" {
		root, err := filepath.Abs(override)
		if err != nil {
			return "", err
		}
		if !hasBoard(root) {
			return "", errorf(CodeNoBoard, "AGENT_KANBAN_ROOT is %s but it holds no %s/board.json", root, DirName)
		}
		return root, nil
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	if top, mainTop, ok := checkoutTops(abs); ok {
		rel, err := filepath.Rel(top, abs)
		if err != nil {
			rel = "."
		}
		if root, ok := walkUpForBoard(filepath.Join(mainTop, rel)); ok {
			return root, nil
		}
	} else if root, ok := walkUpForBoard(abs); ok {
		return root, nil
	}
	return "", errorf(CodeNoBoard, "no board found from %s; run agent-kanban init", abs)
}

// InitTarget is where init creates a board by default: the main checkout's top, mapped out of
// a worktree, or start itself outside git.
func InitTarget(start string) (string, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	if _, mainTop, ok := checkoutTops(abs); ok {
		return mainTop, nil
	}
	return abs, nil
}

func hasBoard(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, DirName, "board.json"))
	return err == nil && !info.IsDir()
}

func walkUpForBoard(dir string) (string, bool) {
	for {
		if hasBoard(dir) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// checkoutTops finds the nearest .git above dir. top is the checkout holding it; mainTop is the
// main checkout's top, which differs from top inside a linked worktree.
func checkoutTops(dir string) (top, mainTop string, ok bool) {
	for d := dir; ; {
		gitPath := filepath.Join(d, ".git")
		if info, err := os.Lstat(gitPath); err == nil {
			if info.IsDir() {
				return d, d, true
			}
			if info.Mode().IsRegular() {
				return d, mainFromGitFile(d, gitPath), true
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", "", false
		}
		d = parent
	}
}

// mainFromGitFile follows a .git file the way git does. A linked worktree's gitdir holds a
// commondir file pointing at the shared repository; when that is a folder named .git, its parent
// is the main checkout. Other layouts ask git, and fall back to the folder itself (a submodule
// or a --separate-git-dir checkout, which are their own main checkouts).
func mainFromGitFile(top, gitPath string) string {
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return top
	}
	line := strings.TrimSpace(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	if !strings.HasPrefix(line, "gitdir:") {
		return top
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	gitdir = filepath.FromSlash(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return top
	}
	cdir := filepath.FromSlash(strings.TrimSpace(string(common)))
	if !filepath.IsAbs(cdir) {
		cdir = filepath.Join(gitdir, cdir)
	}
	cdir = filepath.Clean(cdir)
	if filepath.Base(cdir) == ".git" {
		return filepath.Dir(cdir)
	}
	if main, ok := gitMainWorktree(top); ok {
		return main
	}
	return top
}

// gitMainWorktree asks git for the main worktree: the first entry of `git worktree list`.
func gitMainWorktree(dir string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", false
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if p, ok := strings.CutPrefix(sc.Text(), "worktree "); ok {
			return filepath.Clean(filepath.FromSlash(p)), true
		}
	}
	return "", false
}
