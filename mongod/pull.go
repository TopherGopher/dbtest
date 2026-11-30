package mongod

import (
	"context"
	"errors"

	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/internal/pull"
)

// mongoDBImages finds MongoDB's own images, such as the community server,
// on quay.io, where MongoDB publishes the same images as on Docker Hub.
var mongoDBImages = pull.HubMirror("mongodb", "quay.io")

// pullShared pulls image through the shared pulls, from its mirrors in turn
// if its registry cannot serve it, and returns the reference it was pulled
// as.
// inStart says the pull is part of Start rather than PullImage, which
// decides what a timed-out pull advises.
func pullShared(ctx context.Context, docker dockerclient.Client, image string, cfg config, inStart bool) (string, error) {
	ref, err := pullFrom(ctx, docker, image, cfg)
	var timedOut *pull.TimeoutError
	if errors.As(err, &timedOut) {
		return "", &pullTimeoutError{err: timedOut, inStart: inStart}
	}
	// A caller that gave up is not told to log in to Docker Hub.
	var everyFailed *pull.SourcesError
	if errors.As(err, &everyFailed) && ctx.Err() == nil {
		return "", &sourcesFailedError{err: err, image: image, listed: len(cfg.sources) > 0}
	}
	return ref, err
}

// pullFrom pulls from MONGOTEST_IMAGES's entries, in order, when it gave the
// image, and otherwise from Docker Hub, the image's mirror and its copy.
func pullFrom(ctx context.Context, docker dockerclient.Client, image string, cfg config) (string, error) {
	return pull.Shared(ctx, docker, pull.Request{Image: image, List: cfg.sources,
		Mirrors: []pull.Mirror{pull.OfficialImages, mongoDBImages, pull.Copies},
		InOrder: cfg.pullInOrder, Timeout: cfg.pullTimeout, Logger: cfg.logger})
}

// announceMirror logs that an image is used under another registry's name,
// which a caller reading the log would otherwise not expect.
func announceMirror(logger dockerclient.Logger, image, pulled string) {
	if pulled != image {
		logger.Info("Using the image under the name of the registry that provided it.", "image", image, "pulled", pulled)
	}
}

// sourcesFailedError is a pull that failed at the image's registry and at
// every mirror, with what a caller of this package can do about it. It
// matches each failure, so it matches dockerclient.ErrRateLimited when a
// rate limit was among them.
type sourcesFailedError struct {
	err    error
	image  string
	listed bool // MONGOTEST_IMAGES gave the registries
}

func (e *sourcesFailedError) Error() string {
	if e.listed {
		return e.err.Error() + ". Correct " + EnvImages + ", or pull one of its entries with a Docker CLI that is logged in"
	}
	return e.err.Error() + ". Pull it with a Docker CLI that is logged in to Docker Hub (docker login, then docker pull " +
		e.image + "), or set " + EnvImage + " to an image on a registry this host can reach"
}

func (e *sourcesFailedError) Unwrap() error { return e.err }
