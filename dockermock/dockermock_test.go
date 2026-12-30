package dockermock_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerapi"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
)

func TestMockRecordsEveryCall(t *testing.T) {
	m := &dockermock.Mock{}
	ctx := context.Background()

	_ = m.Host()
	_ = m.ImagePull(ctx, "mongo:8")
	_, _ = m.ImageInspect(ctx, "mongo:8")
	_, _, _ = m.ContainerCreate(ctx, "n", dockerclient.ContainerConfig{Image: "mongo:8"})
	_ = m.ContainerStart(ctx, "c1")
	_, _ = m.ContainerInspect(ctx, "c1")
	_, _ = m.ContainerTop(ctx, "c1")
	_ = m.CopyToContainer(ctx, "c1", "/tmp", nil)
	_ = m.CopyArchiveToContainer(ctx, "c1", "/tmp", bytes.NewReader(nil))
	_, _ = m.ExecCreate(ctx, "c1", dockerclient.ExecConfig{Cmd: []string{"true"}})
	_ = m.ExecStartTo(ctx, "e1", nil, nil)
	_, _ = m.ExecInspect(ctx, "e1")
	_, _ = m.Exec(ctx, "c1", "true")
	_ = m.ContainerRemove(ctx, "c1", dockerclient.RemoveOptions{})

	want := []string{
		"Host", "ImagePull", "ImageInspect", "ContainerCreate", "ContainerStart",
		"ContainerInspect", "ContainerTop", "CopyToContainer", "CopyArchiveToContainer",
		"ExecCreate", "ExecStartTo", "ExecInspect", "Exec", "ContainerRemove",
	}
	assert.Equal(t, want, m.Methods(), "every method must record its call, in the order they were made")
}

func TestMockUnsetFunctionsSucceed(t *testing.T) {
	m := &dockermock.Mock{}
	ctx := context.Background()
	// A test that only cares about one call should not have to script the
	// rest, so an unset field succeeds with a zero result.
	require.NoError(t, m.ContainerStart(ctx, "c1"), "an unset function must succeed")
	id, warnings, err := m.ContainerCreate(ctx, "", dockerclient.ContainerConfig{})
	require.NoError(t, err, "an unset create must succeed")
	assert.Empty(t, id, "an unset create returns the zero id")
	assert.Empty(t, warnings, "an unset create returns no warnings")
	assert.Equal(t, "mock://dockermock", m.Host(), "Host reports a recognisable placeholder")
}

func TestMockArgumentsAndReset(t *testing.T) {
	m := &dockermock.Mock{}
	ctx := context.Background()
	cfg := dockerclient.ContainerConfig{Image: "mongo:8"}
	_, _, _ = m.ContainerCreate(ctx, "mongotest-1", cfg)

	calls := m.CallsTo("ContainerCreate")
	require.Len(t, calls, 1, "one create was made")
	require.Len(t, calls[0].Args, 2, "create records its name and config, the context excluded")
	assert.Equal(t, "mongotest-1", calls[0].Args[0], "the name is recorded so a test can assert on it")
	assert.Equal(t, cfg, calls[0].Args[1], "the config is recorded as passed")

	m.Reset()
	assert.Empty(t, m.Calls(), "Reset forgets the recorded calls")
	require.NoError(t, m.ContainerStart(ctx, "c1"), "the mock still works after a reset")
	assert.Len(t, m.Calls(), 1, "recording resumes after a reset")
}

func TestMockFunctionsAreCalled(t *testing.T) {
	sentinel := &dockerclient.StatusError{StatusCode: 500, Message: "boom", Method: "POST", Path: "/x"}
	m := &dockermock.Mock{
		ContainerStartFunc: func(ctx context.Context, id string) error { return sentinel },
	}
	err := m.ContainerStart(context.Background(), "c1")
	assert.Same(t, sentinel, err, "a set function decides the result")
}

func TestFakeRejectsSameInputAsARealClient(t *testing.T) {
	f := dockermock.NewFake()
	ctx := context.Background()
	// A double that accepts what a daemon refuses hides bugs until
	// production, so the Fake runs the same validation.
	err := f.ImagePull(ctx, "Mongo:8")
	assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "an uppercase repository must be refused")
	_, _, err = f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8", ExposedPorts: map[string]struct{}{"0/tcp": {}}})
	assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "port 0 must be refused")
	err = f.CopyToContainer(ctx, "c1", "/tmp", []dockerclient.File{{Name: "../escape"}})
	assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "a name escaping the destination must be refused")
}

func TestFakeRemoveRunningNeedsForce(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	require.NoError(t, f.ContainerStart(ctx, id), "start")

	err = f.ContainerRemove(ctx, id, dockerclient.RemoveOptions{})
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "removing a running container without Force is a conflict, as it is for a daemon")
	require.NoError(t, f.ContainerRemove(ctx, id, dockerclient.RemoveOptions{Force: true}), "Force removes it")
	assert.Empty(t, f.Containers(), "nothing is left behind")
}

func TestFakeTopNeedsARunningContainer(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8", Cmd: []string{"--replSet", "rs0"}})
	require.NoError(t, err, "create")

	_, err = f.ContainerTop(ctx, id)
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "a stopped container has no process table, which the daemon reports as a conflict")

	require.NoError(t, f.ContainerStart(ctx, id), "start")
	top, err := f.ContainerTop(ctx, id)
	require.NoError(t, err, "top on a running container")
	require.Len(t, top.Processes, 1, "the default process table has one row")
	assert.Contains(t, top.Processes[0][1], "--replSet", "the row reflects the container's command")
}

func TestFakeAssignsHostPorts(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	cfg := dockerclient.ContainerConfig{
		Image: "mongo:8",
		HostConfig: &dockerclient.HostConfig{PortBindings: map[string][]dockerclient.PortBinding{
			"27017/tcp": {{HostIP: "127.0.0.1", HostPort: ""}},
		}},
	}
	first, _, err := f.ContainerCreate(ctx, "", cfg)
	require.NoError(t, err, "first create")
	second, _, err := f.ContainerCreate(ctx, "", cfg)
	require.NoError(t, err, "second create")

	a, err := f.ContainerInspect(ctx, first)
	require.NoError(t, err, "inspect first")
	b, err := f.ContainerInspect(ctx, second)
	require.NoError(t, err, "inspect second")
	assert.NotEmpty(t, a.HostPort("27017/tcp"), "an empty HostPort must be filled in, as the daemon does")
	assert.NotEqual(t, a.HostPort("27017/tcp"), b.HostPort("27017/tcp"),
		"two containers must not be given the same host port, or parallel tests would collide")
}

func TestFakeKeepsTheNetworkAContainerWasCreatedOn(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	hostConfig := &dockerclient.HostConfig{NetworkMode: "ci-net"}
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8", HostConfig: hostConfig})
	require.NoError(t, err, "create on a network")
	require.NoError(t, f.ContainerStart(ctx, id), "start")

	hostConfig.NetworkMode = "other-net" // a caller reusing its request
	info, err := f.ContainerInspect(ctx, id)

	require.NoError(t, err, "inspect")
	assert.Contains(t, info.NetworkSettings.Networks, "ci-net", "a container stays on the network it was created on, as with a daemon")
	assert.NotContains(t, info.NetworkSettings.Networks, "other-net", "a later change to the request does not move it")
}

func TestFakePullFuncCanFail(t *testing.T) {
	f := dockermock.NewFake()
	f.PullFunc = func(ref string) error {
		return &dockerclient.PullError{Ref: ref, Message: "manifest unknown"}
	}
	err := f.ImagePull(context.Background(), "mongo:nope")
	assert.ErrorIs(t, err, dockerclient.ErrPull, "PullFunc decides the outcome of a pull")
	_, err = f.ImageInspect(context.Background(), "mongo:nope")
	assert.True(t, dockerclient.IsNotFound(err), "a failed pull must not record the image as present")
}

func TestDaemonRoutingIgnoresVersionPrefix(t *testing.T) {
	d := dockermock.NewDaemon()
	t.Cleanup(d.Close)
	d.ServeDefaults()

	c, err := dockerapi.New(dockerapi.WithHost(d.Host()))
	require.NoError(t, err, "a client against the fake daemon must construct")
	info, err := c.ContainerInspect(context.Background(), dockermock.DefaultContainerID)
	require.NoError(t, err, "inspect through the versioned path must match the unversioned route")
	assert.Equal(t, dockermock.DefaultContainerName, info.Name, "the default route answers with the documented name")

	reqs := d.Requests()
	require.Len(t, reqs, 2, "version negotiation, then the inspect")
	assert.Equal(t, "/version", reqs[0].RawPath, "negotiation is unversioned")
	assert.Equal(t, "/v1.44"+"/containers/"+dockermock.DefaultContainerID+"/json", reqs[1].RawPath, "later requests carry the negotiated version")
	assert.Equal(t, "/containers/"+dockermock.DefaultContainerID+"/json", reqs[1].Path, "Path has the version prefix removed for matching")
}

func TestDaemonUnmatchedRouteIs404(t *testing.T) {
	d := dockermock.NewDaemon(dockermock.OverTCP())
	t.Cleanup(d.Close)
	d.ServeVersion(dockermock.DefaultAPIVersion, dockermock.DefaultMinAPIVersion)

	c, err := dockerapi.New(dockerapi.WithHost(d.Host()))
	require.NoError(t, err, "client construction")
	_, err = c.ContainerInspect(context.Background(), "abc")
	assert.True(t, dockerclient.IsNotFound(err), "an unregistered route answers 404 like the daemon does, got %v", err)
}

func TestDaemonHandleReplacesARoute(t *testing.T) {
	d := dockermock.NewDaemon()
	t.Cleanup(d.Close)
	d.ServeDefaults()
	// Re-registering must replace, so a test can override one default.
	d.Handle("GET", "/containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		dockermock.Error(w, http.StatusConflict, "busy with "+dockermock.PathParam(r, "id"))
	})

	c, err := dockerapi.New(dockerapi.WithHost(d.Host()))
	require.NoError(t, err, "client construction")
	_, err = c.ContainerInspect(context.Background(), "abc")
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "the replacement route decides the answer")
	assert.Contains(t, err.Error(), "busy with abc", "the path parameter reaches the handler")
}

func TestDaemonResetForgetsRequests(t *testing.T) {
	d := dockermock.NewDaemon()
	t.Cleanup(d.Close)
	d.ServeDefaults()
	c, err := dockerapi.New(dockerapi.WithHost(d.Host()))
	require.NoError(t, err, "client construction")
	require.NoError(t, c.ContainerStart(context.Background(), "abc"), "start")
	require.NotEmpty(t, d.Requests(), "requests are recorded")

	d.Reset()
	assert.Empty(t, d.Requests(), "Reset forgets recorded requests")
	require.NoError(t, c.ContainerStart(context.Background(), "abc"), "the daemon still serves after a reset")
	assert.Len(t, d.Requests(), 1, "recording resumes, and negotiation is not repeated")
}

func TestFakeCreateWithANameInUseConflicts(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	cfg := dockerclient.ContainerConfig{Image: "mongo:8"}
	_, _, err := f.ContainerCreate(ctx, "web", cfg)
	require.NoError(t, err, "the first create with the name")

	_, _, err = f.ContainerCreate(ctx, "web", cfg)
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "a daemon refuses a name that is in use")
	assert.Len(t, f.Containers(), 1, "the refused create must not leave a second container")
}

func TestFakeExecNeedsARunningContainer(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	cfg := dockerclient.ExecConfig{Cmd: []string{"true"}}

	_, err = f.ExecCreate(ctx, id, cfg)
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "a daemon refuses an exec in a container that is not running")
	_, err = f.Exec(ctx, id, "true")
	assert.ErrorIs(t, err, dockerclient.ErrConflict, "Exec is refused the same way")

	require.NoError(t, f.ContainerStart(ctx, id), "start")
	_, err = f.ExecCreate(ctx, id, cfg)
	assert.NoError(t, err, "a running container accepts an exec")
}

func TestFakeAcceptsAContainerNameWhereItAcceptsAnID(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "web", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")

	require.NoError(t, f.ContainerStart(ctx, "web"), "start by name")
	info, err := f.ContainerInspect(ctx, "web")
	require.NoError(t, err, "inspect by name")
	assert.Equal(t, id, info.ID, "the name must find the container created under it")
	assert.True(t, info.State.Running, "the start by name must have started that container")

	require.NoError(t, f.ContainerRemove(ctx, "web", dockerclient.RemoveOptions{Force: true}), "remove by name")
	assert.Empty(t, f.Containers(), "the remove by name must remove that container")
}

func TestFakeRefusesACancelledContext(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	live := context.Background()
	id, _, err := f.ContainerCreate(live, "web", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	require.NoError(t, f.ContainerStart(live, id), "start")
	execID, err := f.ExecCreate(live, id, dockerclient.ExecConfig{Cmd: []string{"true"}})
	require.NoError(t, err, "exec create")
	before := f.Containers()

	ctx, cancel := context.WithCancel(live)
	cancel()
	calls := map[string]func() error{
		"ImagePull":    func() error { return f.ImagePull(ctx, "mongo:7") },
		"ImageInspect": func() error { _, err := f.ImageInspect(ctx, "mongo:8"); return err },
		"ContainerCreate": func() error {
			_, _, err := f.ContainerCreate(ctx, "other", dockerclient.ContainerConfig{Image: "mongo:8"})
			return err
		},
		"ContainerStart":   func() error { return f.ContainerStart(ctx, id) },
		"ContainerRemove":  func() error { return f.ContainerRemove(ctx, id, dockerclient.RemoveOptions{Force: true}) },
		"ContainerInspect": func() error { _, err := f.ContainerInspect(ctx, id); return err },
		"ContainerLogsTo":  func() error { return f.ContainerLogsTo(ctx, id, nil, nil) },
		"ContainerTop":     func() error { _, err := f.ContainerTop(ctx, id); return err },
		"CopyToContainer": func() error {
			return f.CopyToContainer(ctx, id, "/tmp", []dockerclient.File{{Name: "a", Content: []byte("a")}})
		},
		"CopyArchiveToContainer": func() error { return f.CopyArchiveToContainer(ctx, id, "/tmp", bytes.NewReader(nil)) },
		"ExecCreate": func() error {
			_, err := f.ExecCreate(ctx, id, dockerclient.ExecConfig{Cmd: []string{"true"}})
			return err
		},
		"ExecStartTo": func() error { return f.ExecStartTo(ctx, execID, nil, nil) },
		"ExecInspect": func() error { _, err := f.ExecInspect(ctx, execID); return err },
		"Exec":        func() error { _, err := f.Exec(ctx, id, "true"); return err },
	}
	for name, call := range calls {
		assert.ErrorIs(t, call(), context.Canceled, "%s must return the context's error", name)
	}
	assert.Equal(t, before, f.Containers(), "a cancelled call must change nothing")
}

func TestFakeHooksMayCallBackIntoTheFake(t *testing.T) {
	// within fails the test, naming the deadlock, when call does not return.
	within := func(t *testing.T, call func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			call()
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the call did not return: a hook that calls back into the Fake deadlocks it")
		}
	}
	started := func(t *testing.T) (*dockermock.Fake, string) {
		f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
		id, _, err := f.ContainerCreate(context.Background(), "", dockerclient.ContainerConfig{Image: "mongo:8"})
		require.NoError(t, err, "create")
		require.NoError(t, f.ContainerStart(context.Background(), id), "start")
		return f, id
	}

	t.Run("ExecFunc", func(t *testing.T) {
		f, id := started(t)
		f.ExecFunc = func(string, []string) dockerclient.ExecResult {
			return dockerclient.ExecResult{Stdout: strconv.Itoa(len(f.Containers()))}
		}
		var res dockerclient.ExecResult
		var err error
		within(t, func() { res, err = f.Exec(context.Background(), id, "true") })
		require.NoError(t, err, "exec")
		assert.Equal(t, "1", res.Stdout, "the hook's answer must come back")
	})
	t.Run("Processes", func(t *testing.T) {
		f, id := started(t)
		f.Processes = func(dockermock.ContainerState) [][]string {
			_ = f.Containers()
			return [][]string{{"1", "mongod"}}
		}
		var top dockerclient.Top
		var err error
		within(t, func() { top, err = f.ContainerTop(context.Background(), id) })
		require.NoError(t, err, "top")
		assert.Equal(t, [][]string{{"1", "mongod"}}, top.Processes, "the hook's rows must come back")
	})
}

func TestFakeNameIsFreeAgainAfterRemove(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	cfg := dockerclient.ContainerConfig{Image: "mongo:8"}
	id, _, err := f.ContainerCreate(ctx, "web", cfg)
	require.NoError(t, err, "create")
	require.NoError(t, f.ContainerRemove(ctx, id, dockerclient.RemoveOptions{}), "remove")

	_, _, err = f.ContainerCreate(ctx, "web", cfg)
	assert.NoError(t, err, "a removed container's name must be free to use again")
}

func TestFakeRefusedExecLeavesNoExecBehind(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	_, err = f.ExecCreate(ctx, id, dockerclient.ExecConfig{Cmd: []string{"true"}})
	require.ErrorIs(t, err, dockerclient.ErrConflict, "an exec in a stopped container is refused")

	_, err = f.ExecInspect(ctx, "exec00000002")
	assert.ErrorIs(t, err, dockerclient.ErrNotFound, "the refused exec must not exist")
}

func TestFakeKeepsNothingTheCallerCanChange(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	cfg := dockerclient.ContainerConfig{Image: "mongo:8", Cmd: []string{"--a"}, Labels: map[string]string{"k": "v"}}
	id, _, err := f.ContainerCreate(ctx, "", cfg)
	require.NoError(t, err, "create")
	content := []byte("body")
	require.NoError(t, f.CopyToContainer(ctx, id, "/tmp", []dockerclient.File{{Name: "a", Content: content}}), "copy")

	cfg.Cmd[0], cfg.Labels["k"], content[0] = "--changed", "changed", 'X'
	got := f.Containers()[0]
	assert.Equal(t, []string{"--a"}, got.Config.Cmd, "changing the caller's Cmd must not change the container")
	assert.Equal(t, "v", got.Config.Labels["k"], "changing the caller's Labels must not change the container")
	assert.Equal(t, "body", string(got.Files["/tmp/a"]), "changing the caller's file content must not change the container")
}

func TestFakeArchiveReaderMayCallTheFake(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	pr, pw := io.Pipe()
	go func() {
		_ = f.Containers() // a producer that calls the Fake while the Fake reads it
		pw.Close()
	}()
	done := make(chan error, 1)
	go func() { done <- f.CopyArchiveToContainer(ctx, id, "/tmp", pr) }()
	select {
	case err := <-done:
		assert.NoError(t, err, "an empty archive is accepted")
	case <-time.After(5 * time.Second):
		t.Fatal("CopyArchiveToContainer did not return: it holds the Fake's lock while it reads the archive")
	}
}

func TestFakeStoresReaderBackedFilesAndOnlyFiles(t *testing.T) {
	f := dockermock.NewFake(dockermock.WithImages("mongo:8"))
	ctx := context.Background()
	id, _, err := f.ContainerCreate(ctx, "", dockerclient.ContainerConfig{Image: "mongo:8"})
	require.NoError(t, err, "create")
	disk, err := os.CreateTemp(t.TempDir(), "f")
	require.NoError(t, err, "temp file")
	defer disk.Close()
	_, err = disk.WriteString("skipped|kept")
	require.NoError(t, err, "fill")
	_, err = disk.Seek(8, io.SeekStart)
	require.NoError(t, err, "partly read")
	files := []dockerclient.File{
		{Name: "dir/buffer", Reader: bytes.NewBufferString("streamed")},
		{Name: "dir/file", Reader: disk},
	}
	require.NoError(t, f.CopyToContainer(ctx, id, "/tmp", files), "copy reader-backed files")
	want := map[string][]byte{"/tmp/dir/buffer": []byte("streamed"), "/tmp/dir/file": []byte("kept")}
	assert.Equal(t, want, f.Containers()[0].Files, "Files must hold exactly the file contents, from the reader's current position, and no directory entries")
}

func TestFakeLeavesTheReaderUnreadForAMissingContainer(t *testing.T) {
	f := dockermock.NewFake()
	buf := bytes.NewBufferString("untouched")
	err := f.CopyToContainer(context.Background(), "missing", "/tmp", []dockerclient.File{{Name: "a", Reader: buf}})
	assert.ErrorIs(t, err, dockerclient.ErrNotFound, "a copy to a missing container is not found")
	assert.Equal(t, 9, buf.Len(), "the reader must not be consumed")
}
