package color

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSprint(t *testing.T) {
	defer func(v bool) { NoColor = v }(NoColor)

	NoColor = false
	assert.Equal(t, "\x1b[36mweb\x1b[0m", CyanString("web"))
	assert.Equal(t, "\x1b[32m3 loads\x1b[0m", GreenString("%d loads", 3))
	assert.Equal(t, "\x1b[31m100%\x1b[0m", RedString("100%"))

	NoColor = true
	assert.Equal(t, "web", CyanString("web"))
	assert.Equal(t, "3 loads", GreenString("%d loads", 3))
}
