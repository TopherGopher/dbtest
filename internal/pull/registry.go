package pull

import (
	"slices"
	"strings"
)

// RegistryProblem says what is wrong with a registry given as the prefix
// under which Docker Hub's paths are kept, or returns "" if it is a host and
// an optional path, such as "ghcr.io/tophergopher/dbtest".
func RegistryProblem(registry string) string {
	first, _, _ := strings.Cut(registry, "/")
	switch {
	case registry == "":
		return "is empty"
	case strings.Contains(registry, "://"):
		return "starts with a scheme, which a registry does not have"
	case !isRegistryHost(first):
		return "does not start with a host: a host has a dot or a colon, or is localhost"
	}
	return ""
}

// HubRepository returns the path on Docker Hub of an image name that has no
// tag or digest, with "library/" spelled out for an official image. It
// reports false when the name is on another registry.
func HubRepository(name string) (string, bool) {
	registry, path := splitRegistry(name)
	if !slices.Contains(dockerHubNames, registry) {
		return "", false
	}
	if !strings.Contains(path, "/") {
		path = "library/" + path
	}
	return path, true
}
