package dockerclient

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Stream types used in the daemon's multiplexed attach format.
const (
	streamStdin  byte = 0
	streamStdout byte = 1
	streamStderr byte = 2
	// streamSystemErr carries an error message from the daemon itself, for
	// example when the container stops mid-exec.
	streamSystemErr byte = 3
)

// maxFrame bounds a single frame to guard against a corrupt header.
const maxFrame = 64 << 20

// maxSystemError bounds how much of a daemon error frame is kept.
const maxSystemError = 64 << 10

// Demux reads the daemon's multiplexed stream, which an exec and a
// container's log both use, until EOF. It copies stdout frames to stdout and
// stderr frames to stderr as they arrive. Neither writer may be nil: a client
// whose caller passes nil gives Demux io.Discard.
//
// A stream that ends in the middle of a frame yields a StreamError wrapping
// io.ErrUnexpectedEOF, and a system error frame yields a StreamError that
// carries the daemon's message.
func Demux(r io.Reader, stdout, stderr io.Writer) error {
	// A frame is an 8-byte header (stream type, three zero bytes, big-endian
	// uint32 payload length) and then the payload.
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return &StreamError{Problem: "reading a stream frame header", Err: err}
		}
		size := binary.BigEndian.Uint32(hdr[4:8])
		if size > maxFrame {
			return &StreamError{Problem: fmt.Sprintf("a stream frame claims %d bytes, above the %d byte limit", size, maxFrame)}
		}
		var dst io.Writer
		var sysErr bytes.Buffer
		switch hdr[0] {
		case streamStdin, streamStdout:
			dst = stdout
		case streamStderr:
			dst = stderr
		case streamSystemErr:
			dst = &sysErr
		default:
			return &StreamError{Problem: fmt.Sprintf("unknown stream type %d in a stream frame", hdr[0])}
		}
		if err := copyFrame(dst, r, size, hdr[0] == streamSystemErr); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return &StreamError{Problem: "reading a stream frame payload", Err: err}
		}
		if hdr[0] == streamSystemErr {
			return &StreamError{Problem: "the daemon reported an error in the stream: " + strings.TrimSpace(sysErr.String())}
		}
	}
}

// copyFrame copies one frame's payload to dst. It keeps at most
// maxSystemError bytes of a daemon error frame, and reads and drops the rest
// so the stream stays in step. A payload cut short is io.ErrUnexpectedEOF.
func copyFrame(dst io.Writer, r io.Reader, size uint32, capped bool) error {
	if capped && size > maxSystemError {
		dst = &limitedWriter{w: dst, left: maxSystemError}
	}
	_, err := io.CopyN(dst, r, int64(size))
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// limitedWriter passes on the first left bytes and silently drops the rest.
type limitedWriter struct {
	w    io.Writer
	left int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if keep := min(n, l.left); keep > 0 {
		if _, err := l.w.Write(p[:keep]); err != nil {
			return 0, err
		}
		l.left -= keep
	}
	return n, nil
}
