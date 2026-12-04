package dockerapi

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/tophergopher/dbtest/dockerclient"
)

// CopyToContainer writes files under destDir inside the container. The tar
// archive is streamed to the daemon as it is produced; nothing is buffered
// beyond the individual file contents the caller already holds. destDir must
// already exist in the container; intermediate directories named in the
// file paths are created. It works on a container that has been created but
// not yet started, which is how TLS material is injected before mongod runs.
// A file may stream from a Reader, which is read once: the copy is not retried.
func (c *Client) CopyToContainer(ctx context.Context, id, destDir string, files []File) error {
	if err := validateFiles(files); err != nil {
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
// already has a tar stream (a file on disk, a pipe); CopyToContainer is the
// convenience wrapper for a handful of in-memory files. Directories are never
// overwritten by files or vice versa (noOverwriteDirNonDir).
func (c *Client) CopyArchiveToContainer(ctx context.Context, id, destDir string, archive io.Reader) error {
	id, err := checkID("container", id)
	if err != nil {
		return err
	}
	destDir, err = checkDestDir(destDir)
	if err != nil {
		return err
	}
	if archive == nil {
		return invalidArg("archive", "", "no tar stream was given", "Pass an io.Reader that yields a tar archive")
	}
	p := "/containers/" + id + "/archive"
	q := url.Values{"path": {destDir}, "noOverwriteDirNonDir": {"true"}}
	resp, err := c.doRaw(ctx, http.MethodPut, p, q, archive, true, "application/x-tar")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode >= 400:
		return c.statusError(resp, http.MethodPut, p)
	}
	return unexpectedStatus(http.MethodPut, p, resp.StatusCode)
}
