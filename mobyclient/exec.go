package mobyclient

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/moby/moby/client"

	"github.com/tophergopher/dbtest/dockerclient"
)

// ExecCreate registers a command to run inside a container and returns the
// exec instance id. stdout and stderr are always captured separately; no
// TTY is allocated.
func (c *Client) ExecCreate(ctx context.Context, containerID string, cfg dockerclient.ExecConfig) (string, error) {
	containerID, err := dockerclient.CheckID("container", containerID)
	if err != nil {
		return "", err
	}
	if err := cfg.Validate(c.cli.ClientVersion()); err != nil {
		return "", err
	}
	opts := client.ExecCreateOptions{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cfg.Cmd,
		Env:          cfg.Env,
		WorkingDir:   cfg.WorkingDir,
	}
	res, err := c.cli.ExecCreate(ctx, containerID, opts)
	if err != nil {
		return "", c.mapErr(http.MethodPost, "/containers/"+containerID+"/exec", err)
	}
	return res.ID, nil
}

// ExecStartTo runs a created exec instance, writing its stdout and stderr
// into the given writers as the process produces them. Either writer may be
// nil to discard that stream.
func (c *Client) ExecStartTo(ctx context.Context, execID string, stdout, stderr io.Writer) error {
	execID, err := dockerclient.CheckID("exec", execID)
	if err != nil {
		return err
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	attached, err := c.cli.ExecAttach(ctx, execID, client.ExecAttachOptions{})
	if err != nil {
		return c.mapErr(http.MethodPost, "/exec/"+execID+"/start", err)
	}
	defer attached.Close()
	// Reading the stream does not watch ctx, so close the connection when
	// ctx ends to unblock the read.
	stop := context.AfterFunc(ctx, func() { attached.Close() })
	defer stop()
	return ctxErr(ctx, dockerclient.Demux(attached.Reader, stdout, stderr))
}

// ctxErr returns the context's error in place of err when the context has
// ended, because a read that fails after ctx closed the connection reports
// the closed connection, not why it was closed.
func ctxErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// ExecInspect reports whether an exec instance is still running and, once
// it is not, its exit code.
func (c *Client) ExecInspect(ctx context.Context, execID string) (dockerclient.ExecInspect, error) {
	execID, err := dockerclient.CheckID("exec", execID)
	if err != nil {
		return dockerclient.ExecInspect{}, err
	}
	res, err := c.cli.ExecInspect(ctx, execID, client.ExecInspectOptions{})
	if err != nil {
		return dockerclient.ExecInspect{}, c.mapErr(http.MethodGet, "/exec/"+execID+"/json", err)
	}
	return dockerclient.ExecInspect{ID: res.ID, Running: res.Running, ExitCode: res.ExitCode, ContainerID: res.ContainerID}, nil
}

// Exec runs a command inside a container, waits for it to finish, and
// returns its output and exit code. A non-zero exit code is reported in the
// result, not as an error, because a failing command is a normal outcome
// the caller usually wants to inspect.
func (c *Client) Exec(ctx context.Context, containerID string, cmd ...string) (dockerclient.ExecResult, error) {
	if len(cmd) == 0 {
		return dockerclient.ExecResult{}, dockerclient.ErrNoCommand
	}
	execID, err := c.ExecCreate(ctx, containerID, dockerclient.ExecConfig{Cmd: cmd})
	if err != nil {
		return dockerclient.ExecResult{}, err
	}
	var out, errOut strings.Builder
	if err := c.ExecStartTo(ctx, execID, &out, &errOut); err != nil {
		return dockerclient.ExecResult{}, err
	}
	res := dockerclient.ExecResult{Stdout: out.String(), Stderr: errOut.String()}
	code, err := dockerclient.WaitExecExit(ctx, c, execID)
	res.ExitCode = code
	return res, err
}
