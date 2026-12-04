package pull

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestARegistryIsAHostAndAnOptionalPath(t *testing.T) {
	for _, registry := range []string{"docker.io", "public.ecr.aws/docker", "ghcr.io/tophergopher/dbtest", "localhost", "localhost:5000", "mirror:5000/team"} {
		assert.Empty(t, RegistryProblem(registry), "%q is a registry", registry)
	}
	for _, registry := range []string{"", "https://docker.io", "tophergopher", "tophergopher/dbtest"} {
		assert.NotEmpty(t, RegistryProblem(registry), "%q is not a registry", registry)
	}
}

func TestAnImageNameIsOnDockerHubUnlessItNamesAnotherRegistry(t *testing.T) {
	cases := []struct {
		name, path string
		onHub      bool
	}{
		{"postgres", "library/postgres", true},
		{"postgis/postgis", "postgis/postgis", true},
		{"docker.io/library/postgres", "library/postgres", true},
		{"docker.io/postgis/postgis", "postgis/postgis", true},
		{"mirror.corp.example/postgres", "", false},
		{"localhost:5000/team/postgres", "", false},
	}
	for _, tc := range cases {
		path, onHub := HubRepository(tc.name)

		assert.Equal(t, tc.onHub, onHub, "%q on Docker Hub", tc.name)
		assert.Equal(t, tc.path, path, "the path of %q on Docker Hub", tc.name)
	}
}
