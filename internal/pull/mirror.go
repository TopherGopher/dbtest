package pull

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tophergopher/dbtest/dockerclient"
)

// A Mirror serves Docker Hub's images under another registry's name: the
// same image, with the same digest, at the same path and tag.
type Mirror struct {
	// Prefix is where the mirror keeps Docker Hub's paths, such as
	// "public.ecr.aws/docker".
	Prefix string
	// Namespace is the Docker Hub namespace it serves, such as "library".
	Namespace string
	// Repositories, when set, are the only repositories it serves, such as
	// "library/mongo", and Namespace is not used.
	Repositories []string
}

// OfficialImages finds Docker Hub's official images, such as mongo, on
// Amazon ECR Public, where Docker and AWS publish the same images.
var OfficialImages = HubMirror("library", "public.ecr.aws/docker")

// CopiedImages are the Docker Hub paths of the images that the Copy images
// workflow copies to this project's packages on ghcr.io: every image the
// packages pull by default, and every image this repository's tests pull.
// The list in .github/scripts/copy-images.sh must match it, and a test
// checks that.
var CopiedImages = []string{
	"library/mongo:8.0",
	"library/mongo:8",
	"library/mongo:7.0",
	"library/mongo:6.0",
	"library/mongo:4.4",
	"mongodb/mongodb-community-server:8.0-ubi9",
	"mongodb/mongodb-atlas-local:8.0",
	"mongodb/mongodb-enterprise-server:8.0-ubi9",
	"library/postgres:18",
	"library/postgres:17",
}

// CopiesRegistry is where the Copy images workflow keeps the copies. The
// workflow must name the same place, and a test checks that.
const CopiesRegistry = "ghcr.io/tophergopher/dbtest"

// Copies is ghcr.io, for every tag of a repository the Copy images workflow
// serves. A tag it has not copied is simply not found there.
var Copies = Mirror{Prefix: CopiesRegistry, Repositories: repositories(CopiedImages)}

// HubMirror returns a Mirror for one Docker Hub namespace, which the mirror
// serves under prefix: HubMirror("mongodb", "quay.io") finds
// docker.io/mongodb/x:1 at quay.io/mongodb/x:1.
func HubMirror(namespace, prefix string) Mirror {
	return Mirror{Prefix: prefix, Namespace: namespace}
}

// Name returns the mirror's name for an image on Docker Hub, if it serves
// it. The tag or digest is kept, so a pull by digest gets exactly that
// content from the mirror, or fails.
func (m Mirror) Name(ref string) (string, bool) {
	path, ok := dockerHubPath(ref)
	if !ok || !m.serves(path) {
		return "", false
	}
	return m.Prefix + "/" + path, true
}

// path returns the Docker Hub path of one of the mirror's names.
func (m Mirror) path(ref string) (string, bool) {
	rest, ok := strings.CutPrefix(ref, m.Prefix+"/")
	if !ok || !m.serves(rest) {
		return "", false
	}
	if _, err := dockerclient.ParseImageRef(ref); err != nil {
		return "", false
	}
	return rest, true
}

// serves reports whether the mirror has the image at path on Docker Hub.
func (m Mirror) serves(path string) bool {
	if len(m.Repositories) > 0 {
		return slices.Contains(m.Repositories, repository(path))
	}
	return strings.HasPrefix(path, m.Namespace+"/")
}

// repositories returns the repository of each path, once each.
func repositories(paths []string) []string {
	var repos []string
	for _, path := range paths {
		if repo := repository(path); !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}

// repository returns a path without its tag or digest.
func repository(path string) string {
	name, _, _ := strings.Cut(path, "@")
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return name
}

// dockerHubNames are the registry names that mean Docker Hub.
var dockerHubNames = []string{"docker.io", "index.docker.io", "registry-1.docker.io"}

// dockerHubPath returns ref's repository path, tag and digest, if ref names
// an image on Docker Hub. Docker Hub's short forms are spelled out, so
// "mongo" is "library/mongo:latest".
func dockerHubPath(ref string) (string, bool) {
	parsed, err := dockerclient.ParseImageRef(ref)
	if err != nil {
		return "", false
	}
	registry, path := splitRegistry(parsed.Name)
	if !slices.Contains(dockerHubNames, registry) {
		return "", false
	}
	if !strings.Contains(path, "/") {
		path = "library/" + path
	}
	return path + versionSuffix(parsed), true
}

// splitRegistry separates the registry from a repository name. Docker treats
// the first part of a name as a registry only if it has a dot or a port, or
// is localhost; otherwise the name is on Docker Hub.
func splitRegistry(name string) (registry, path string) {
	first, rest, found := strings.Cut(name, "/")
	if found && isRegistryHost(first) {
		return first, rest
	}
	return "docker.io", name
}

// isRegistryHost reports whether the first part of a name is a registry.
func isRegistryHost(part string) bool {
	return strings.ContainsAny(part, ".:") || part == "localhost"
}

// versionSuffix renders a reference's tag and digest as they follow its name.
func versionSuffix(ref dockerclient.ImageRef) string {
	suffix := ""
	if ref.Tag != "" {
		suffix = ":" + ref.Tag
	}
	if ref.Digest != "" {
		suffix += "@" + ref.Digest
	}
	return suffix
}

// SourcesError is a pull that failed at every registry it tried, with each
// registry's latest failure, in the fixed order. errors.Is checks each
// failure, so it matches dockerclient.ErrRateLimited if any registry was
// refused by a rate limit.
type SourcesError struct {
	Image    string          // the reference asked for
	Failures []SourceFailure // one for each source tried, in order
}

// SourceFailure is why one source could not provide an image.
type SourceFailure struct {
	Ref string // the reference pulled from that source
	Err error
}

func (e *SourcesError) Error() string {
	parts := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		parts[i] = f.Ref + ": " + daemonMessage(f.Err)
	}
	return fmt.Sprintf("no registry could provide %s (%s)", e.Image, strings.Join(parts, "; "))
}

func (e *SourcesError) Unwrap() []error {
	errs := make([]error, len(e.Failures))
	for i, f := range e.Failures {
		errs[i] = f.Err
	}
	return errs
}

// failedAt returns nil for no failures, the failure itself for one, and a
// *SourcesError for more.
func failedAt(image string, failures []SourceFailure) error {
	switch len(failures) {
	case 0:
		return nil
	case 1:
		return failures[0].Err
	}
	return &SourcesError{Image: image, Failures: failures}
}

// daemonMessage returns the daemon's own message for a failed pull. It
// leaves out the advice the client adds, because that advice is about the
// image asked for, not the source that failed.
func daemonMessage(err error) string {
	var pull *dockerclient.PullError
	if errors.As(err, &pull) {
		return pull.Message
	}
	var status *dockerclient.StatusError
	if errors.As(err, &status) {
		return status.Message
	}
	return err.Error()
}
