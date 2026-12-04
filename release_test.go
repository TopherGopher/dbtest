package dbtest_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fullHash = "0123456789abcdef0123456789abcdef01234567"

// checkGoWorkflow runs the release check with a fake gh that prints out, as
// the real gh prints after the script's --jq filter. It returns the script's
// exit status.
func checkGoWorkflow(t *testing.T, out, commit string) int {
	t.Helper()
	bin := t.TempDir()
	fake := "#!/bin/sh\nprintf '%s' '" + out + "'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755), "the fake gh must be written")

	cmd := exec.Command("bash", ".github/scripts/check-go-workflow.sh", commit)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	require.True(t, errors.As(err, &exit), "the script must run and exit, not fail to start")
	return exit.ExitCode()
}

// A release must not be tagged on a commit whose Go workflow has not passed.
func TestCheckGoWorkflowPassesOnlyAFinishedSuccessfulRun(t *testing.T) {
	cases := []struct {
		name   string
		out    string
		commit string
		want   int
	}{
		{"a completed success passes", "completed success", fullHash, 0},
		{"a failure fails", "completed failure", fullHash, 1},
		{"a cancelled run fails", "completed cancelled", fullHash, 1},
		{"a run in progress fails", "in_progress ", fullHash, 1},
		{"no run fails", "", fullHash, 1},
		{"a short hash fails even when the run passed", "completed success", "0123456", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, checkGoWorkflow(t, c.out, c.commit), "the exit status must tell whether the release may go ahead")
		})
	}
}
