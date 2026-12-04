package pull

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWhereAMirrorServesAnImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	cases := []struct{ ref, want string }{
		{"mongo", "public.ecr.aws/docker/library/mongo:latest"},
		{"mongo:7", "public.ecr.aws/docker/library/mongo:7"},
		{"library/mongo:7", "public.ecr.aws/docker/library/mongo:7"},
		{"docker.io/mongo:7", "public.ecr.aws/docker/library/mongo:7"},
		{"docker.io/library/mongo:7", "public.ecr.aws/docker/library/mongo:7"},
		{"index.docker.io/library/mongo:7", "public.ecr.aws/docker/library/mongo:7"},
		{"mongo@" + digest, "public.ecr.aws/docker/library/mongo@" + digest},
		{"mongo:7@" + digest, "public.ecr.aws/docker/library/mongo:7@" + digest},
		{"mongodb/mongodb-community-server:8.0-ubi9", "quay.io/mongodb/mongodb-community-server:8.0-ubi9"},
		{"docker.io/mongodb/mongodb-atlas-local:8.0", "quay.io/mongodb/mongodb-atlas-local:8.0"},
	}
	mirrors := []Mirror{OfficialImages, HubMirror("mongodb", "quay.io")}
	for _, tc := range cases {
		var found []string
		for _, mirror := range mirrors {
			if name, ok := mirror.Name(tc.ref); ok {
				found = append(found, name)
			}
		}
		assert.Equal(t, []string{tc.want}, found, "%s is the same image on one mirror, at the same tag or digest", tc.ref)
	}
}

func TestAnImageOffDockerHubOrOutsideTheNamespaceHasNoMirror(t *testing.T) {
	for _, ref := range []string{
		"bitnami/mongodb:8.0",                   // another Docker Hub namespace
		"public.ecr.aws/docker/library/mongo:7", // already a mirror
		"quay.io/mongodb/mongodb-community-server:8.0-ubi9",
		"localhost/mongo:7", // a local registry, though its name has no dot
		"registry.example.com:5000/mongo:7",
		"registry.example.com/library/mongo:7", // the namespace, on another registry
		"localhost:5000/mongodb/x:1",
		"Docker.io/library/mongo:7", // docker would take this for another registry
		"Not A Reference",
	} {
		_, ok := OfficialImages.Name(ref)
		assert.False(t, ok, "%s is not one of Docker Hub's official images", ref)
		_, ok = HubMirror("mongodb", "quay.io").Name(ref)
		assert.False(t, ok, "%s is not one of MongoDB's images on Docker Hub", ref)
	}
}

func TestOnlyTheCopiedImagesAreLookedForOnGHCR(t *testing.T) {
	cases := []struct{ ref, want string }{
		{"mongo:8.0", "ghcr.io/tophergopher/dbtest/library/mongo:8.0"},
		{"mongo:4.4", "ghcr.io/tophergopher/dbtest/library/mongo:4.4"},
		{"mongo:5.0", "ghcr.io/tophergopher/dbtest/library/mongo:5.0"},
		{"mongo:8.3", "ghcr.io/tophergopher/dbtest/library/mongo:8.3"},
		{"mongo:9.0", "ghcr.io/tophergopher/dbtest/library/mongo:9.0"},
		{"docker.io/library/postgres:17", "ghcr.io/tophergopher/dbtest/library/postgres:17"},
		{"mongodb/mongodb-atlas-local:8.0", "ghcr.io/tophergopher/dbtest/mongodb/mongodb-atlas-local:8.0"},
	}
	for _, tc := range cases {
		got, ok := Copies.Name(tc.ref)
		assert.True(t, ok, "%s is copied", tc.ref)
		assert.Equal(t, tc.want, got, "so ghcr.io is asked for it, at the same path and tag")
	}
	// A tag the copy job does not make could only be on ghcr.io if someone
	// else put it there, so ghcr.io is never asked for it.
	for _, ref := range []string{"mongo", "mongo:latest", "postgres:16", "mongo:8.0@sha256:" + strings.Repeat("d", 64),
		"bitnami/mongodb:8.0", "Not A Reference"} {
		_, ok := Copies.Name(ref)
		assert.False(t, ok, "%s is not copied, so ghcr.io is not asked for it", ref)
	}
}

func TestAMirrorsNameMapsBackToDockerHub(t *testing.T) {
	cases := []struct {
		mirror Mirror
		ref    string
	}{
		{OfficialImages, "public.ecr.aws/docker/library/mongo:4.4"},
		{HubMirror("mongodb", "quay.io"), "quay.io/mongodb/mongodb-community-server:8.0-ubi9"},
		{Copies, "ghcr.io/tophergopher/dbtest/library/postgres:18"},
	}
	for _, tc := range cases {
		path, ok := tc.mirror.path(tc.ref)
		require.True(t, ok, "%s is one of the mirror's names", tc.ref)
		back, ok := tc.mirror.Name("docker.io/" + path)
		assert.True(t, ok, "Docker Hub's name for %s maps to the mirror again", tc.ref)
		assert.Equal(t, tc.ref, back, "to the same name")
	}
	_, ok := OfficialImages.path("public.ecr.aws/docker/bitnami/mongodb:8.0")
	assert.False(t, ok, "a name outside the namespace the mirror serves is not its own")
	path, ok := OfficialImages.path("public.ecr.aws/docker/library/mongo")
	require.True(t, ok, "a name with no tag is the mirror's too")
	assert.Equal(t, "library/mongo:latest", path, "and means the latest tag, as Docker Hub's name for it does")
}

func TestTheCopyJobCopiesExactlyTheImagesPullsLookForOnGHCR(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/copy-images.yml")
	require.NoError(t, err, "the copy job's workflow is in the repository")
	_, rest, found := strings.Cut(string(workflow), "\n        image:\n")
	require.True(t, found, "the workflow lists its images in a matrix")
	var listed []string
	for _, line := range strings.Split(rest, "\n") {
		image, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			break
		}
		listed = append(listed, image)
	}

	assert.ElementsMatch(t, CopiedImages, listed, "the job copies every image pulls look for on ghcr.io, and nothing else")
	assert.Contains(t, string(workflow), "copy-images.sh "+CopiesRegistry, "the job copies to the registry pulls look in")
}

// The Go workflow tests each version in its mongod-versions matrix with the
// copy of that version's image, so every one must be copied.
func TestEveryVersionTheGoWorkflowTestsIsCopied(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/go.yml")
	require.NoError(t, err, "the Go workflow is in the repository")
	match := regexp.MustCompile(`(?m)^\s+mongo: \[(.*)\]$`).FindStringSubmatch(string(workflow))
	require.NotNil(t, match, "the workflow lists the MongoDB versions it tests in a matrix")
	versions := regexp.MustCompile(`\d+\.\d+`).FindAllString(match[1], -1)
	require.NotEmpty(t, versions, "the matrix lists versions")
	for _, v := range versions {
		assert.Contains(t, CopiedImages, "library/mongo:"+v, "the version the Go workflow tests is copied to ghcr.io")
	}
}

// An image reference comes from the caller or the environment, so the
// mapping must take any text.
func FuzzHubMirror(f *testing.F) {
	for _, seed := range []string{
		"mongo", "mongo:7", "library/mongo", "docker.io/library/mongo:8.0", "index.docker.io/mongo",
		"mongodb/mongodb-community-server:8.0-ubi9", "mongo@sha256:" + strings.Repeat("c", 64),
		"localhost:5000/mongo", "quay.io/mongodb/x:1", "",
	} {
		f.Add(seed)
	}
	mongoDB := HubMirror("mongodb", "quay.io")
	f.Fuzz(func(t *testing.T, ref string) {
		for _, m := range []Mirror{OfficialImages, mongoDB, Copies} {
			mirrored, ok := m.Name(ref)
			if !ok {
				continue
			}
			assert.True(t, strings.HasPrefix(mirrored, m.Prefix+"/"), "a mirror's name is on the mirror")
			_, again := m.Name(mirrored)
			assert.False(t, again, "and a mirror's name is not mirrored again")
			path, back := m.path(mirrored)
			assert.True(t, back, "a mirror's name maps back to Docker Hub")
			hub, _ := dockerHubPath(ref)
			assert.Equal(t, hub, path, "to the image it came from")
		}
	})
}
