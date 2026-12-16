package runtime_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/shopware/shopware-cli/internal/orchestration/runtime"
)

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(data []byte) (int, error) { return f(data) }

func TestSameWriter(t *testing.T) {
	var shared bytes.Buffer
	uncomparable := writerFunc(func(data []byte) (int, error) { return len(data), nil })

	assert.True(t, runtime.SameWriter(nil, nil))
	assert.True(t, runtime.SameWriter(&shared, &shared))
	assert.False(t, runtime.SameWriter(&shared, &bytes.Buffer{}))
	assert.False(t, runtime.SameWriter(uncomparable, uncomparable), "uncomparable writers must not panic")
}

func TestEffectiveGracePeriod(t *testing.T) {
	assert.Equal(t, runtime.DefaultGracePeriod, runtime.Options{}.EffectiveGracePeriod())
	assert.Equal(t, time.Minute, runtime.Options{GracePeriod: time.Minute}.EffectiveGracePeriod())
	assert.Zero(t, runtime.Options{GracePeriod: -1}.EffectiveGracePeriod())
}
