package mobyclient

import (
	"context"
	"io"
	"net/http"

	"github.com/moby/moby/client"

	"github.com/tophergopher/dbtest/dockerclient"
)

// CopyToContainer writes files under destDir inside the container. The tar
// archive is streamed to the daemon as it is produced, through an io.Pipe,
// rather than built in memory first. It works on a container that has been
// created but not yet started, which is how material such as TLS
// certificates is put in place before the process runs.
// A file may stream from a Reader, which is read once: the copy is not retried.
func (c *Client) CopyToContainer(ctx context.Context, id, destDir string, files []dockerclient.File) error {
	if err := dockerclient.ValidateFiles(files); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	go func() {
		// Any write error (including the daemon closing the request early)
		// ends the archive; a tar error is handed to the reader side so the
		// request fails with it.
		pw.CloseWithError(dockerclient.WriteTar(pw, files))
	}()
	err := c.CopyArchiveToContainer(ctx, id, destDir, pr)
	// Make sure the writer goroutine is released if the request failed
	// before consuming the whole archive.
	_ = pr.Close()
	return err
}

// CopyArchiveToContainer uploads a tar archive read from archive and
// extracts it under destDir inside the container. Use it when the caller
// already has a tar stream; CopyToContainer is the convenience wrapper for a
// handful of in-memory files. Directories are never overwritten by files or
// vice versa.
func (c *Client) CopyArchiveToContainer(ctx context.Context, id, destDir string, archive io.Reader) error {
	id, err := dockerclient.CheckID("container", id)
	if err != nil {
		return err
	}
	destDir, err = dockerclient.CheckDestDir(destDir)
	if err != nil {
		return err
	}
	if archive == nil {
		return dockerclient.InvalidArgument("archive", "", "no tar stream was given", "Pass an io.Reader that yields a tar archive")
	}
	opts := client.CopyToContainerOptions{DestinationPath: destDir, Content: archive}
	if _, err := c.cli.CopyToContainer(ctx, id, opts); err != nil {
		return c.mapErr(http.MethodPut, "/containers/"+id+"/archive", err)
	}
	return nil
}
