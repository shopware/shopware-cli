package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsWithin(t *testing.T) {
	for _, tc := range []struct {
		directory, path string
		expected        bool
	}{
		{directory: "/shop", path: "/shop", expected: true},
		{directory: "/shop", path: "/shop/custom/plugins", expected: true},
		{directory: "/", path: "/shop", expected: true},
		{directory: "/shop", path: "/shop-old", expected: false},
		{directory: "/shop", path: "/shop/../plugins", expected: false},
		{directory: "/shop/custom", path: "/shop", expected: false},
	} {
		assert.Equal(t, tc.expected, IsWithin(tc.directory, tc.path), "%s in %s", tc.path, tc.directory)
	}
}
