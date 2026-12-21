package orchestration_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/orchestration"
)

func TestSelectRuntime(t *testing.T) {
	for name, tc := range map[string]struct {
		explicit, configured string
		expected             string
	}{
		"docker project":                        {configured: "docker", expected: orchestration.RuntimeDocker},
		"local project":                         {configured: "local", expected: orchestration.RuntimeLocal},
		"ssh project":                           {configured: "ssh", expected: orchestration.RuntimeLocal},
		"nothing configured":                    {expected: orchestration.RuntimeLocal},
		"explicit docker without configuration": {explicit: "docker", expected: orchestration.RuntimeDocker},
		"explicit local wins over docker":       {explicit: "local", configured: "docker", expected: orchestration.RuntimeLocal},
		"explicit docker wins over local":       {explicit: "docker", configured: "local", expected: orchestration.RuntimeDocker},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, orchestration.SelectRuntime(tc.explicit, tc.configured))
		})
	}
}

func TestValidateRuntime(t *testing.T) {
	assert.NoError(t, orchestration.ValidateRuntime(""))
	assert.NoError(t, orchestration.ValidateRuntime("docker"))
	assert.Error(t, orchestration.ValidateRuntime("podman"))
}
