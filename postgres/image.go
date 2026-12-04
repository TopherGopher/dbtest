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
