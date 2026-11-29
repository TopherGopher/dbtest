package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
)

func TestAPullTimeoutLeftUnsetIsTheDefault(t *testing.T) {
	t.Setenv(EnvPullTimeout, "")

	c, err := newConfig(DefaultOptions())

	require.NoError(t, err, "the default options are valid")
	assert.Equal(t, DefaultPullTimeout, c.pullTimeout, "with no option and no variable, a pull gets the default timeout")
}

// DBTEST_POSTGRES_IMAGES comes from the environment, so its parsing must take
// any text, and every image it accepts must be one docker accepts.
func FuzzImagesVariable(f *testing.F) {
	for _, seed := range []string{"", "postgres:18", "ghcr.io/tophergopher/dbtest/library/postgres:18, postgres:18", ",,", "postgres:18,not an image", "17"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		images, err := parseImageList(raw)
		if err != nil {
			return
		}
		assert.NotEmpty(t, images, "a list it accepts has an entry to pull")
		for _, image := range images {
			_, err := dockerclient.ParseImageRef(image)
			assert.NoError(t, err, "%q gave %q, which docker would refuse", raw, image)
		}
	})
}
