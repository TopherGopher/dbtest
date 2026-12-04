package dockerclient_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/dockermock"
)

func TestDemuxEmptyStream(t *testing.T) {
	var out, errOut bytes.Buffer
	require.NoError(t, dockerclient.Demux(bytes.NewReader(nil), &out, &errOut), "an empty stream is a clean EOF")
	assert.Empty(t, out.String(), "nothing on stdout")
	assert.Empty(t, errOut.String(), "nothing on stderr")
}

func TestStreamErrorUnwrapsItsCause(t *testing.T) {
	assert.ErrorIs(t, errors.Unwrap(&dockerclient.StreamError{Err: io.EOF}), io.EOF, "StreamError unwraps its cause")
}

func TestDemuxKeepsOnlyTheStartOfAHugeErrorFrame(t *testing.T) {
	stream := append(dockermock.Frame(3, strings.Repeat("e", 1<<20)), dockermock.Frame(1, "after")...)
	err := dockerclient.Demux(bytes.NewReader(stream), io.Discard, io.Discard)
	var se *dockerclient.StreamError
	require.ErrorAs(t, err, &se, "a daemon error frame is a stream error")
	assert.Less(t, len(se.Problem), 100<<10, "the message must be capped, not the whole frame")
}

func TestDemuxSplitsStdoutFromStderr(t *testing.T) {
	stream := append(dockermock.Frame(dockermock.StreamStdout, "out "), dockermock.Frame(2, "err")...)
	stream = append(stream, dockermock.Frame(dockermock.StreamStdout, "more")...)
	var out, errOut bytes.Buffer
	require.NoError(t, dockerclient.Demux(bytes.NewReader(stream), &out, &errOut), "a well-formed stream")
	assert.Equal(t, "out more", out.String(), "stdout frames are joined in order")
	assert.Equal(t, "err", errOut.String(), "stderr frames go to the stderr writer")
}

func TestDemuxCutMidFrameIsAStreamError(t *testing.T) {
	stream := dockermock.Frame(dockermock.StreamStdout, "hello")[:10]
	err := dockerclient.Demux(bytes.NewReader(stream), io.Discard, io.Discard)
	require.ErrorIs(t, err, dockerclient.ErrStream, "a stream cut mid-frame is a stream error")
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "the cause is an unexpected EOF")
}
