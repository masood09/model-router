package repocheck

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bannedWordsEnv names a contributor's private banned-word list. It is unset
// in CI, which then checks only the patterns.
const bannedWordsEnv = "MODEL_ROUTER_BANNED_WORDS_FILE"

// TestRepositoryHasNoEnvironmentSpecificContent scans every tracked file. It
// skips where there is no git checkout, such as the Nix build sandbox.
func TestRepositoryHasNoEnvironmentSpecificContent(t *testing.T) {
	root, files := trackedFiles(t)

	var banned []string
	if path := os.Getenv(bannedWordsEnv); path != "" {
		words, err := LoadBannedWords(path)
		if err != nil {
			t.Fatalf("%s: %v", bannedWordsEnv, err)
		}
		banned = words
	}

	for _, name := range files {
		full := filepath.Join(root, name)
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue // deleted in the working tree, a symlink or a submodule
		}
		content, err := os.ReadFile(full) // #nosec G304 -- a tracked file
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range Scan(name, content, banned) {
			t.Error(f)
		}
	}
}

// trackedFiles returns the repository root and its tracked files, relative to
// the root.
func trackedFiles(t *testing.T) (string, []string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, err := git(t, ".", "rev-parse", "--show-toplevel")
	if err != nil {
		t.Skipf("not in a git checkout: %v", err)
	}
	top := strings.TrimSpace(string(root))
	out, err := git(t, top, "ls-files", "-z")
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var files []string
	for _, name := range bytes.Split(out, []byte{0}) {
		if len(name) > 0 {
			files = append(files, string(name))
		}
	}
	if len(files) == 0 {
		t.Fatal("git ls-files listed no files")
	}
	return top, files
}

func git(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd.Output()
}
