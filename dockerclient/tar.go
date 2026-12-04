package dockerclient

import (
	"archive/tar"
	"io"
	"path"
	"sort"
	"time"
)

// WriteTar streams a tar archive to w: a directory entry for every
// intermediate directory, then the files in the order given. Callers must
// validate files with ValidateFiles first.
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
		hdr := &tar.Header{
			Name:     path.Clean(f.Name),
			Mode:     int64(mode.Perm()),
			Size:     int64(len(f.Content)),
			Typeflag: tar.TypeReg,
			ModTime:  now,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return &StreamError{Problem: "writing tar header for " + f.Name, Err: err}
		}
		if _, err := tw.Write(f.Content); err != nil {
			return &StreamError{Problem: "writing tar content for " + f.Name, Err: err}
		}
	}
	if err := tw.Close(); err != nil {
		return &StreamError{Problem: "finishing tar archive", Err: err}
	}
	return nil
}
