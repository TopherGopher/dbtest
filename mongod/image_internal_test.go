package mongod

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/internal/pull"
)

// These tests are inside the package because why a reference is refused, and
// where it came from, reach a caller only as the words of the error.

func TestARefusedImageNamesWhereItCameFrom(t *testing.T) {
	t.Setenv(EnvImages, "") // CI sets it for the integration tests
	const notAReference = "mongo:8:0"
	cases := []struct {
		source string
		refuse func(t testing.TB) error
	}{
		{"WithImage", func(testing.TB) error {
			_, err := newConfig(DefaultOptions().WithImage(notAReference))
			return err
		}},
		{EnvImage, func(t testing.TB) error {
			t.Setenv(EnvImage, notAReference)
			_, err := newConfig(DefaultOptions())
			return err
		}},
		{"ParseMongoImage", func(testing.TB) error {
			_, err := ParseMongoImage(notAReference)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			err := tc.refuse(t)

			var refused *imageRefError
			require.ErrorAs(t, err, &refused, "a reference that cannot be an image is refused")
			assert.Equal(t, tc.source, refused.source, "and the error names the option or variable to correct")
			assert.Equal(t, notAReference, refused.ref, "with the value it was given")
		})
	}
}

func TestAnEmptyReferenceNamesTheFunctionThatGotIt(t *testing.T) {
	for _, ref := range []string{"", "  "} {
		_, err := ParseMongoImage(ref)

		var refused *optionError
		require.ErrorAs(t, err, &refused, "an empty reference is refused")
		assert.Equal(t, "ParseMongoImage", refused.option, "and the error names the function that was called")
		assert.ErrorIs(t, err, ErrEmptyImage, "it still matches the sentinel for an empty image")
		assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "and an invalid argument")
	}
}

func TestWhyAnImageIsRefused(t *testing.T) {
	cases := []struct {
		ref  string
		want error
	}{
		{"https://mirror.corp.example/mongo", errImageHasScheme},
		{"docker://mongo:8", errImageHasScheme},
		{"mongo:8:0", errNotAnImage},
		{"mongo:", errNotAnImage},
		{"Mongo:8", errNotAnImage},
		{"8.0!", errNotAVersion},
		{"v8", errLeadingV},
		{"v8.0", errLeadingV},
		{"v8-alpine", errLeadingV},
	}
	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			_, err := ParseMongoImage(tc.ref)

			assert.ErrorIs(t, err, tc.want, "the reason that applies")
		})
	}
}

func TestEveryDefaultImageHasACopyOnGHCR(t *testing.T) {
	for _, image := range []MongoImage{ImageDockerHub, ImageCommunity, ImageEnterprise, ImageAtlasLocal} {
		t.Setenv(EnvImage, "")
		c, err := newConfig(DefaultOptions().WithMongoImage(image))
		require.NoError(t, err, "the default %s is a valid start", image.Repository)
		_, ok := pull.Copies.Name(c.image.Reference())
		assert.True(t, ok, "a pull of the default %s falls back to its copy, so the copy job must make it", c.image.Reference())
	}
}

func TestAPullTimeoutLeftUnsetIsTheDefault(t *testing.T) {
	t.Setenv(EnvPullTimeout, "")

	c, err := newConfig(DefaultOptions())

	require.NoError(t, err, "the default options are valid")
	assert.Equal(t, DefaultPullTimeout, c.pullTimeout, "with no option and no variable, a pull gets the default timeout")
}

// MONGOTEST_IMAGES comes from the environment, so its parsing must take any
// text, and every image it accepts must be one docker accepts.
func FuzzImagesVariable(f *testing.F) {
	for _, seed := range []string{"", "mongo:8.0", "ghcr.io/tophergopher/dbtest/library/mongo:8.0, mongo:8.0", ",,", "mongo:8.0,Bad Ref!!", "8.0"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		images, err := parseImageList(raw)
		if err != nil {
			return
		}
		assert.NotEmpty(t, images, "a list it accepts has an entry to pull")
		for _, image := range images {
			_, err := dockerclient.ParseImageRef(image.Reference())
			assert.NoError(t, err, "%q gave %q, which docker would refuse", raw, image.Reference())
		}
	})
}
