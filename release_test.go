package dbtest_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fullHash = "0123456789abcdef0123456789abcdef01234567"

// runsBody is the JSON the API returns for the Go workflow's runs: one run
// with the given status and conclusion, as it reports them. An unfinished run
// has a null conclusion.
func runsBody(status, conclusion string) string {
	if conclusion != "null" {
		conclusion = `"` + conclusion + `"`
	}
	return fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"status":%q,"conclusion":%s}]}`, status, conclusion)
}

const noRunsBody = `{"total_count":0,"workflow_runs":[]}`

// checkGoWorkflow runs the release check with a fake gh, and returns the
// script's exit status and standard error. The fake prints body, as gh does
// for the one request the script must make, and fails any other request.
func checkGoWorkflow(t *testing.T, body string, ghExit int, commit string) (int, string) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		_, err := exec.LookPath(tool)
		require.NoError(t, err, "the script needs %s on PATH, and so does this test", tool)
	}

	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "body.json"), []byte(body), 0o600), "the fake's reply must be written")
	want := "repos/{owner}/{repo}/actions/workflows/go.yml/runs?head_sha=" + fullHash + "&event=push&branch=main"
	fake := fmt.Sprintf(`#!/bin/sh
if [ "$#" != 2 ] || [ "$1" != api ] || [ "$2" != %q ]; then
	echo "unexpected request: $*" >&2
	exit 2
fi
cat "%s/body.json"
exit %d
`, want, bin, ghExit)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755), "the fake gh must be written")

	var stderr bytes.Buffer
	cmd := exec.Command("bash", ".github/scripts/check-go-workflow.sh", commit)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return 0, stderr.String()
	}
	var exit *exec.ExitError
	require.True(t, errors.As(err, &exit), "the script must run and exit, not fail to start")
	return exit.ExitCode(), stderr.String()
}

// A release must not be tagged on a commit whose Go workflow has not passed.
func TestCheckGoWorkflowPassesOnlyAFinishedSuccessfulRun(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		ghExit int
		commit string
		want   int
	}{
		{"a completed success passes", runsBody("completed", "success"), 0, fullHash, 0},
		{"a failure fails", runsBody("completed", "failure"), 0, fullHash, 1},
		{"a cancelled run fails", runsBody("completed", "cancelled"), 0, fullHash, 1},
		{"a run in progress fails", runsBody("in_progress", "null"), 0, fullHash, 1},
		{"a queued run fails", runsBody("queued", "null"), 0, fullHash, 1},
		{"no run fails", noRunsBody, 0, fullHash, 1},
		{"no output fails", "", 0, fullHash, 1},
		{"a gh that fails fails even with a passing reply", runsBody("completed", "success"), 1, fullHash, 1},
		{"a short hash fails even when the run passed", runsBody("completed", "success"), 0, fullHash[:7], 1},
		{"an uppercase hash fails", runsBody("completed", "success"), 0, "0123456789ABCDEF0123456789ABCDEF01234567", 1},
		{"a 41-character hash fails", runsBody("completed", "success"), 0, fullHash + "0", 1},
		{"a valid hash after a newline fails", runsBody("completed", "success"), 0, "junk\n" + fullHash, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, stderr := checkGoWorkflow(t, c.body, c.ghExit, c.commit)
			assert.Equal(t, c.want, got, "the exit status must tell whether the release may go ahead")
			if c.want != 0 {
				assert.NotEmpty(t, stderr, "a refusal must say why, which also shows it failed for the reason intended")
			}
		})
	}
}
