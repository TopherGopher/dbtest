package dockerclient

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"time"
)

// WriteTar streams a tar archive to w: a directory entry for every
// intermediate directory, then the files in the order given. Use it to write
// the archive to an io.Writer of your own; use StreamFiles to hand it to a
// function that reads it. Callers must validate files with ValidateFiles
// first.
func WriteTar(w io.Writer, files []File) error {
	tw := tar.NewWriter(w)
	now := time.Now()

	dirs := map[string]bool{}
	var dirList []string
	for _, f := range files {
		for d := path.Dir(path.Clean(f.Name)); d != "." && d != "/"; d = path.Dir(d) {
			if !dirs[d] {
				dirs[d] = true
				dirList = append(dirList, d)
			}
		}
	}
	sort.Strings(dirList) // parents sort before children
	for _, d := range dirList {
		if err := tw.WriteHeader(&tar.Header{Name: d + "/", Mode: 0o755, Typeflag: tar.TypeDir, ModTime: now}); err != nil {
			return &StreamError{Problem: "writing tar directory entry " + d, Err: err}
		}
	}
	for _, f := range files {
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		size, err := fileSize(f)
		if err != nil {
			return &StreamError{Problem: "finding the size of " + f.Name, Err: err}
		}
		hdr := &tar.Header{
			Name:     path.Clean(f.Name),
			Mode:     int64(mode.Perm()),
			Size:     size,
			Typeflag: tar.TypeReg,
			ModTime:  now,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return &StreamError{Problem: "writing tar header for " + f.Name, Err: err}
		}
		if err := writeContent(tw, f, size); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return &StreamError{Problem: "finishing tar archive", Err: err}
	}
	return nil
}

// writeContent writes one file's bytes, streaming them from its Reader when
// it has one. The tar header already promised size bytes, so a reader that
// yields fewer or more is a StreamError.
func writeContent(tw *tar.Writer, f File, size int64) error {
	if f.Reader == nil {
		if _, err := tw.Write(f.Content); err != nil {
			return &StreamError{Problem: "writing tar content for " + f.Name, Err: err}
		}
		return nil
	}
	n, err := io.Copy(tw, io.LimitReader(f.Reader, size))
	switch {
	case err != nil:
		return &StreamError{Problem: "reading or writing the content of " + f.Name, Err: err}
	case n != size:
		return &StreamError{Problem: fmt.Sprintf("the reader of %s yielded %d bytes, fewer than its size of %d", f.Name, n, size)}
	}
	// One more byte shows that the reader holds more than its size.
	var probe [1]byte
	if got, _ := io.ReadFull(f.Reader, probe[:]); got > 0 {
		return &StreamError{Problem: fmt.Sprintf("the reader of %s yields more than its size of %d bytes", f.Name, size)}
	}
	return nil
}

// fileSize returns how many bytes a file's tar entry holds. See File.Reader
// for the rules.
func fileSize(f File) (int64, error) {
	if f.Reader == nil {
		return int64(len(f.Content)), nil
	}
	if f.Size != 0 {
		return f.Size, nil
	}
	if l, ok := f.Reader.(interface{ Len() int }); ok {
		return int64(l.Len()), nil
	}
	return regularFileRest(f.Reader)
}

// regularFileRest returns what is left of a regular file, or an error for a
// reader that is not one. A file that cannot Seek is taken to be at offset 0.
func regularFileRest(r io.Reader) (int64, error) {
	st, ok := r.(interface{ Stat() (fs.FileInfo, error) })
	if !ok {
		return 0, errNoSize
	}
	info, err := st.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, errNoSize
	}
	var offset int64
	if sk, ok := r.(io.Seeker); ok {
		if offset, err = sk.Seek(0, io.SeekCurrent); err != nil {
			return 0, errNoSize
		}
	}
	return max(info.Size()-offset, 0), nil
}

// errNoSize is why a reader's size could not be found.
var errNoSize = errors.New("the reader does not report its size")

// StreamFiles calls send with a reader of the tar archive of files, and
// returns when send has returned and nothing is reading any file's Reader.
// Use it to upload an archive through a function that reads it; use WriteTar
// to write the archive to an io.Writer of your own.
//
// send must read the archive until EOF, or return an error. StreamFiles
// closes the reader after send returns, so send must not. If send returns nil
// before it has read the whole archive, the rest is dropped and StreamFiles
// returns nil too.
//
// If building the archive fails, as when a Reader fails or yields the wrong
// number of bytes, StreamFiles returns that *StreamError in preference to
// send's error. Otherwise it returns send's error. Callers validate files
// with ValidateFiles first.
func StreamFiles(files []File, send func(archive io.Reader) error) error {
	pr, pw := io.Pipe()
	var tarErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		tarErr = WriteTar(pw, files)
		pw.CloseWithError(tarErr)
	}()
	err := send(pr)
	// Release the writer if send stopped before the whole archive was read:
	// its next write fails, so the wait is for one read of a Reader at most.
	_ = pr.Close()
	<-done
	if tarErr != nil && !errors.Is(tarErr, io.ErrClosedPipe) {
		return tarErr
	}
	return err
}
