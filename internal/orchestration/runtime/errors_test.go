package runtime_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

func TestExitErrorDescribesHowTheProcessEnded(t *testing.T) {
	assert.Contains(t, (&runtime.ExitError{
		Code: 7,
	}).Error(), "7")
	assert.NotContains(t, (&runtime.ExitError{
		Code: -1,
	}).Error(), "-1", "an unknown exit code is not a number to report")
	assert.Contains(t, (&runtime.ExitError{
		Code:   -1,
		Signal: "SIGKILL",
	}).Error(), "SIGKILL")
}
