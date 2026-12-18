package docker_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
	"github.com/shopware/shopware-cli/internal/orchestration/runtime/docker"
)

func TestMissingImageIsPulledWithProgress(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"image": {exitCode: 1, stderr: "No such image"},
		"pull":  {stdout: "Pulling layers\n"},
	}}
	var progress bytes.Buffer

	_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{Stderr: &progress})

	require.NoError(t, err)
	pulled := host.called("pull")
	require.Len(t, pulled, 1)
	assert.Equal(t, []string{"pull", "tools:1"}, pulled[0].args)
	assert.Contains(t, progress.String(), "Pulling layers")
}

func TestImageThatCannotBePulledIsUnavailable(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"image": {exitCode: 1, stderr: "No such image"},
		"pull":  {exitCode: 1, stderr: "pull access denied"},
	}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorIs(t, err, docker.ErrImageUnavailable)
	assert.ErrorContains(t, err, "pull access denied")
}

func TestUnreachableEngineIsNotAnUnavailableImage(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"image": {exitCode: 1, stderr: "Cannot connect"},
		"info":  {exitCode: 1, stderr: "Cannot connect"},
	}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.Error(t, err)
	assert.NotErrorIs(t, err, docker.ErrImageUnavailable)
	assert.Empty(t, host.called("pull"))
}

func TestOptionLikeImageNeverReachesTheEngine(t *testing.T) {
	for _, image := range []string{"", "--privileged", "-v=/:/host"} {
		host := &fakeHost{}

		_, err := docker.New(host, docker.Options{Image: image}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

		require.Error(t, err, image)
		assert.Empty(t, host.calls, image)
	}
}

func TestPresentImageIsNotPulled(t *testing.T) {
	host := &fakeHost{}

	_, err := run(t, host, docker.Options{Image: "tools:1"}, runtime.Command{Name: "true"}, runtime.Options{})

	require.NoError(t, err)
	assert.Empty(t, host.called("pull"))
}

func TestUnreachableEngineIsNotAMissingImage(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"image": {exitCode: 1, stderr: "cannot connect"},
		"info":  {exitCode: 1, stderr: "cannot connect"},
	}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.Error(t, err)
	assert.Empty(t, host.called("pull"))
	assert.Empty(t, host.called("create"))
}

func TestFailedPullCreatesNoContainer(t *testing.T) {
	host := &fakeHost{replies: map[string]reply{
		"image": {exitCode: 1, stderr: "No such image"},
		"pull":  {exitCode: 1, stderr: "manifest unknown"},
	}}

	_, err := docker.New(host, docker.Options{Image: "tools:1"}).Start(t.Context(), runtime.Command{Name: "true"}, runtime.Options{})

	require.ErrorContains(t, err, "manifest unknown")
	assert.Empty(t, host.called("create"))
}
