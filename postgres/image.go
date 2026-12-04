package postgres

import (
	"strings"

	"github.com/tophergopher/dbtest/dockerclient"
)

// officialRepository is the official image, which a lone version names.
const officialRepository = "docker.io/library/postgres"

// parseImage checks a reference and returns the image it names: the
// official image at that tag for a lone version, or the reference as
// written. source names the option or variable that gave it, for the error.
func parseImage(source, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", ErrEmptyImage
	}
	if isVersionWithV(ref) {
		return "", versionWithV(source, ref)
	}
	image := ref
	if isLoneVersion(ref) {
		image = officialRepository + ":" + ref
	}
	if _, err := dockerclient.ParseImageRef(image); err != nil {
		return "", invalidImage(source, ref)
	}
	return image, nil
}

// isVersionWithV reports whether a reference is one word that starts with a
// v and a digit, such as "v17". It is a version written as Go modules write
// them, which no official image's name is.
func isVersionWithV(ref string) bool {
	return !strings.ContainsAny(ref, "/:@") && len(ref) > 1 && ref[0] == 'v' && ref[1] >= '0' && ref[1] <= '9'
}

// isLoneVersion reports whether a reference is a tag and nothing else: one
// word that starts with a digit.
func isLoneVersion(ref string) bool {
	return !strings.ContainsAny(ref, "/:@") && ref[0] >= '0' && ref[0] <= '9'
}

// splitImage splits a reference parseImage accepted into the name, which
// keeps the spelling given, and the version, a digest if there is one. A
// lone version has no name, and a name with no tag or digest has no version.
func splitImage(ref string) (name, version string) {
	if isLoneVersion(ref) {
		return "", ref
	}
	name, digest, _ := strings.Cut(ref, "@")
	name, tag := cutTag(name)
	if digest != "" {
		return name, digest
	}
	return name, tag
}

// cutTag separates a name from its tag. A colon before the last slash is a
// registry port, not a tag.
func cutTag(name string) (string, string) {
	last := strings.LastIndex(name, "/") + 1
	if i := strings.LastIndex(name, ":"); i >= last {
		return name[:i], name[i+1:]
	}
	return name, ""
}
