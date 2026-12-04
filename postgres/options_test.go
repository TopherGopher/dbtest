package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/dockerclient"
	"github.com/tophergopher/dbtest/internal/pull"
	"github.com/tophergopher/dbtest/postgres"
)

func TestTheImageAStartRuns(t *testing.T) {
	cases := []struct {
		name    string
		opts    postgres.Options
		fromEnv string
		want    string
	}{
		{name: "the default", opts: postgres.DefaultOptions(), want: "docker.io/library/postgres:18"},
		{name: "a lone version is the official image at that tag", opts: postgres.DefaultOptions().WithImage("17"),
			want: "docker.io/library/postgres:17"},
		{name: "a name is used as written", opts: postgres.DefaultOptions().WithImage("postgres:17-alpine"),
			want: "postgres:17-alpine"},
		{name: "an extension image keeps its own tags", opts: postgres.DefaultOptions().WithImage("pgvector/pgvector:pg18"),
			want: "pgvector/pgvector:pg18"},
		{name: "a version named earlier applies to a later image", opts: postgres.DefaultOptions().WithImage("17").WithImage("postgis/postgis"),
			want: "postgis/postgis:17"},
		{name: "a later version replaces an earlier one", opts: postgres.DefaultOptions().WithImage("17").WithImage("16"),
			want: "docker.io/library/postgres:16"},
		{name: "a version in a name replaces one named before it", opts: postgres.DefaultOptions().WithImage("17").WithImage("pgvector/pgvector:pg18"),
			want: "pgvector/pgvector:pg18"},
		{name: "a name then a version", opts: postgres.DefaultOptions().WithImage("pgvector/pgvector").WithVersion("pg17"),
			want: "pgvector/pgvector:pg17"},
		{name: "a version then a name", opts: postgres.DefaultOptions().WithVersion("pg17").WithImage("pgvector/pgvector"),
			want: "pgvector/pgvector:pg17"},
		{name: "a version alone is the official image at that tag", opts: postgres.DefaultOptions().WithVersion("17"),
			want: "docker.io/library/postgres:17"},
		{name: "a digest is joined with @", opts: postgres.DefaultOptions().WithVersion("sha256:" + strings.Repeat("ab", 32)),
			want: "docker.io/library/postgres@sha256:" + strings.Repeat("ab", 32)},
		{name: "a name written with a digest keeps it", opts: postgres.DefaultOptions().WithImage("postgres@sha256:" + strings.Repeat("ab", 32)),
			want: "postgres@sha256:" + strings.Repeat("ab", 32)},
		{name: "a name from a registry with a port keeps it", opts: postgres.DefaultOptions().WithImage("localhost:5000/team/postgres:17"),
			want: "localhost:5000/team/postgres:17"},
		{name: "WithVersion beats the variable", opts: postgres.DefaultOptions().WithVersion("17"), fromEnv: "mirror.corp.example/postgres",
			want: "docker.io/library/postgres:17"},
		{name: "the variable when no option names an image", opts: postgres.DefaultOptions(), fromEnv: "public.ecr.aws/docker/library/postgres:18",
			want: "public.ecr.aws/docker/library/postgres:18"},
		{name: "a lone version from the variable", opts: postgres.DefaultOptions(), fromEnv: "16", want: "docker.io/library/postgres:16"},
		{name: "a variable of only spaces is unset", opts: postgres.DefaultOptions(), fromEnv: "  ", want: "docker.io/library/postgres:18"},
		{name: "a name that only starts like a version", opts: postgres.DefaultOptions().WithImage("vault"), want: "vault"},
		{name: "a name that is only a v", opts: postgres.DefaultOptions().WithImage("v"), want: "v"},
		{name: "a name with a tag that starts with v and a digit", opts: postgres.DefaultOptions().WithImage("v8:1.0"), want: "v8:1.0"},
		{name: "a name on Docker Hub that starts with v and a digit", opts: postgres.DefaultOptions().WithImage("docker.io/library/v8"), want: "docker.io/library/v8"},
		{name: "an option wins outright over the variable", opts: postgres.DefaultOptions().WithImage("17"), fromEnv: "mirror.corp.example/postgres",
			want: "docker.io/library/postgres:17"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(postgres.EnvImage, tc.fromEnv)
			m, _ := readyMock(t)
			c := mustStart(t, m, tc.opts)
			_, request := created(t, m)
			assert.Equal(t, tc.want, request.Image, "the container is created from this image")
			assert.Equal(t, tc.want, c.Image(), "and reports it")
		})
	}
}

func TestTheStartTimeout(t *testing.T) {
	cases := []struct {
		name    string
		opts    postgres.Options
		fromEnv string
		want    time.Duration
	}{
		{name: "the default", opts: postgres.DefaultOptions(), want: postgres.DefaultStartTimeout},
		{name: "the variable", opts: postgres.DefaultOptions(), fromEnv: "150ms", want: 150 * time.Millisecond},
		{name: "an option over the variable", opts: postgres.DefaultOptions().WithStartTimeout(120 * time.Millisecond), fromEnv: "1h",
			want: 120 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(postgres.EnvStartTimeout, tc.fromEnv)
			m, _ := servingMock(t, hangUp)
			// The caller's deadline ends a wait of a minute early; the error
			// still reports the start timeout.
			_, err := startWithin(t, m, tc.opts, 300*time.Millisecond)
			var notReady *postgres.NotReadyError
			require.ErrorAs(t, err, &notReady, "nothing answers, so the start ends not ready")
			assert.Equal(t, tc.want, notReady.Timeout, "after the timeout that applies")
		})
	}
}

func TestOptionsThatCannotWorkAreRefused(t *testing.T) {
	cases := []struct {
		name    string
		opts    postgres.Options
		env     map[string]string
		matches error
	}{
		{name: "an empty image", opts: postgres.DefaultOptions().WithImage(" "), matches: postgres.ErrEmptyImage},
		{name: "an image that is not a reference", opts: postgres.DefaultOptions().WithImage("Postgres:17")},
		{name: "an image with a scheme", opts: postgres.DefaultOptions().WithImage("https://docker.io/postgres")},
		{name: "a version docker cannot use as a tag", opts: postgres.DefaultOptions().WithImage("17+1")},
		{name: "a version written with a leading v", opts: postgres.DefaultOptions().WithImage("v17")},
		{name: "an empty version", opts: postgres.DefaultOptions().WithVersion(""), matches: postgres.ErrEmptyVersion},
		{name: "a version docker cannot use as a tag with WithVersion", opts: postgres.DefaultOptions().WithVersion("17+1")},
		{name: "a version with a slash", opts: postgres.DefaultOptions().WithVersion("team/17")},
		{name: "a tag and a digest together", opts: postgres.DefaultOptions().WithVersion("17@sha256:" + strings.Repeat("ab", 32))},
		{name: "WithVersion given a version written with a leading v", opts: postgres.DefaultOptions().WithVersion("v17")},
		{name: "an empty registry", opts: postgres.DefaultOptions().WithVersion("17", "")},
		{name: "a registry with a scheme", opts: postgres.DefaultOptions().WithVersion("17", "https://docker.io")},
		{name: "a registry that does not start with a host", opts: postgres.DefaultOptions().WithVersion("17", "tophergopher")},
		{name: "a registry that ends in a slash", opts: postgres.DefaultOptions().WithVersion("17", "docker.io/")},
		{name: "registries for an image named on a mirror", opts: postgres.DefaultOptions().WithImage("mirror.corp.example/postgres").WithVersion("17", "docker.io")},
		{name: "a version written with a leading v in the variable", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvImage: "v17"}},
		{name: "an empty host address", opts: postgres.DefaultOptions().WithHostIP(""), matches: postgres.ErrEmptyHostIP},
		{name: "a port above the range", opts: postgres.DefaultOptions().WithPort(70000)},
		{name: "a negative port", opts: postgres.DefaultOptions().WithPort(-1)},
		{name: "a negative start timeout", opts: postgres.DefaultOptions().WithStartTimeout(-time.Second)},
		{name: "a negative pull timeout", opts: postgres.DefaultOptions().WithPullTimeout(-time.Second)},
		{name: "an image variable that is not a reference", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvImage: "not an image"}},
		{name: "a start timeout variable that is not a duration", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvStartTimeout: "soon"}},
		{name: "a start timeout variable that is not positive", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvStartTimeout: "0s"}},
		{name: "both image variables", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvImage: "17", postgres.EnvImages: "postgres:17"}},
		{name: "an image list separated by spaces", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvImages: "postgres:17 public.ecr.aws/docker/library/postgres:17"}},
		{name: "an image list with an entry that is not a reference", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvImages: "postgres:17,not an image"}},
		{name: "a pull timeout variable that is not a duration", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvPullTimeout: "soon"}},
		{name: "a pull timeout variable that is not positive", opts: postgres.DefaultOptions(), env: map[string]string{postgres.EnvPullTimeout: "0s"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := readyMock(t)
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			_, err := start(t, m, tc.opts)
			assert.ErrorIs(t, err, dockerclient.ErrInvalidArgument, "a mistake in the options is the caller's to correct")
			if tc.matches != nil {
				assert.ErrorIs(t, err, tc.matches, "and has its own sentinel")
			}
			assert.Empty(t, m.CallsTo("ContainerCreate"), "nothing is created for options that cannot work")
		})
	}
}

func TestPullImageRefusesTheSameMistakes(t *testing.T) {
	m, _ := readyMock(t)
	err := postgres.PullImage(t.Context(), postgres.DefaultOptions().WithDocker(m).WithImage(""))
	assert.ErrorIs(t, err, postgres.ErrEmptyImage, "PullImage checks the options as a start does")
	assert.Empty(t, m.CallsTo("ImagePull"), "and pulls nothing")
}

func TestPullImagePullsOnlyAMissingImage(t *testing.T) {
	m, _ := readyMock(t)
	require.NoError(t, postgres.PullImage(t.Context(), postgres.DefaultOptions().WithDocker(m)), "an image the daemon has needs nothing")
	assert.Empty(t, m.CallsTo("ImagePull"), "so nothing is pulled")

	m.ImageInspectFunc = func(_ context.Context, ref string) (dockerclient.ImageInspect, error) {
		return dockerclient.ImageInspect{}, dockerclient.ErrNotFound
	}
	require.NoError(t, postgres.PullImage(t.Context(), postgres.DefaultOptions().WithDocker(m).WithPullInOrder()), "a missing image is pulled")
	require.Len(t, m.CallsTo("ImagePull"), 1, "once")
	assert.Equal(t, "docker.io/library/postgres:18", m.CallsTo("ImagePull")[0].Args[0], "the image a start would run")
}

func TestWithNameNamesTheContainer(t *testing.T) {
	m, _ := readyMock(t)
	c := mustStart(t, m, postgres.DefaultOptions().WithName("orders-db"))
	name, _ := created(t, m)
	assert.Equal(t, "orders-db", name, "the daemon is asked for that name")
	assert.Equal(t, "orders-db", c.Name(), "and the container reports it")
}

func TestWithLabelAddsToTheRequiredLabel(t *testing.T) {
	m, _ := readyMock(t)
	mustStart(t, m, postgres.DefaultOptions().WithLabel("team", "orders"))
	_, request := created(t, m)
	assert.Equal(t, "orders", request.Labels["team"], "the caller's label is set")
	assert.Equal(t, "regression", request.Labels["mongotest"], "and the label the cleanup command finds is kept")
}

func TestAWithMethodLeavesTheOptionsItWasCalledOnAlone(t *testing.T) {
	base := postgres.DefaultOptions().WithLabel("team", "orders")
	_ = base.WithLabel("team", "billing")
	m, _ := readyMock(t)
	mustStart(t, m, base)
	_, request := created(t, m)
	assert.Equal(t, "orders", request.Labels["team"], "a base shared between tests is never changed by one of them")
}

func TestANilLoggerIsIgnored(t *testing.T) {
	logger := &levelLogger{}
	m, _ := readyMock(t)
	mustStart(t, m, postgres.DefaultOptions().WithLogger(logger).WithLogger(nil))
	assert.NotEmpty(t, logger.at("info"), "the logger given first still gets the start's lines")
}

// goTestDefaultTimeout is how long go test lets a test binary run when no
// -timeout is given.
const goTestDefaultTimeout = 10 * time.Minute

func TestAFailingPullEndsBeforeGoTestsDefaultTimeout(t *testing.T) {
	assert.Less(t, postgres.DefaultPullTimeout, goTestDefaultTimeout, "a pull that keeps failing returns its own error before go test's default -timeout ends the test binary")
}

func TestThePullTimeoutComesFromTheOptionThenTheVariable(t *testing.T) {
	cases := []struct {
		name    string
		opts    postgres.Options
		fromEnv string
		want    time.Duration
	}{
		{name: "the variable", opts: postgres.DefaultOptions(), fromEnv: "40ms", want: 40 * time.Millisecond},
		{name: "an option over the variable", opts: postgres.DefaultOptions().WithPullTimeout(30 * time.Millisecond), fromEnv: "10s",
			want: 30 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(postgres.EnvPullTimeout, tc.fromEnv)
			m := pullMock(t)
			m.ImagePullFunc = func(ctx context.Context, _ string) error {
				<-ctx.Done() // a pull that never finishes
				return ctx.Err()
			}

			err := postgres.PullImage(context.Background(), tc.opts.WithDocker(m))

			var timedOut *pull.TimeoutError
			require.ErrorAs(t, err, &timedOut, "the pull runs out of time")
			assert.Equal(t, tc.want, timedOut.Timeout, "after the timeout that applies")
		})
	}
}
