package pull

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestARefusingSourceIsRetriedForAboutFifteenMinutes(t *testing.T) {
	assert.GreaterOrEqual(t, MaxRetryWait(), 13*time.Minute, "a rate limit that takes minutes to clear is waited out")
	assert.LessOrEqual(t, MaxRetryWait(), 16*time.Minute, "a pull that never works still gives up")
}
