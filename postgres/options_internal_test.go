package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPullTimeoutLeftUnsetIsTheDefault(t *testing.T) {
	t.Setenv(EnvPullTimeout, "")

	c, err := newConfig(DefaultOptions())

	require.NoError(t, err, "the default options are valid")
	assert.Equal(t, DefaultPullTimeout, c.pullTimeout, "with no option and no variable, a pull gets the default timeout")
}
