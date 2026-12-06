package ext

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloneSteps(t *testing.T) {
	branch := cloneSteps("r", "main", "d")
	require.Len(t, branch, 1)
	assert.Equal(t, []string{"git", "clone", "-b", "main", "r", "d"}, branch[0].args)

	tag := cloneSteps("r", "v1.2.3", "d")
	require.Len(t, tag, 1)

	sha := cloneSteps("r", "ef6b26b1383f", "d")
	require.Len(t, sha, 2)
	assert.Equal(t, []string{"git", "checkout", "-q", "ef6b26b1383f"}, sha[1].args)
	assert.Equal(t, "d", sha[1].dir)

	// a branch name that merely looks like hex but is too short stays a branch
	assert.Len(t, cloneSteps("r", "abc12", "d"), 1)
	assert.Len(t, cloneSteps("r", "dead-beef", "d"), 1)
}

func TestInstallPinnedCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	remote := t.TempDir()
	run(remote, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hubctl-x"), []byte("one\n"), 0755))
	run(remote, "add", ".")
	run(remote, "commit", "-q", "-m", "one")
	first := run(remote, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(remote, "hubctl-x"), []byte("two\n"), 0755))
	run(remote, "commit", "-q", "-am", "two")

	dir := filepath.Join(t.TempDir(), "ext")
	require.NoError(t, Install(remote, first, dir))
	got, err := os.ReadFile(filepath.Join(dir, "hubctl-x"))
	require.NoError(t, err)
	assert.Equal(t, "one\n", string(got), "pinned commit, not the branch head")
	assert.Equal(t, first, run(dir, "rev-parse", "HEAD"))
}
