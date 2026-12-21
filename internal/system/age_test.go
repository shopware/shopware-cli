package system

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFormatAge(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for age, want := range map[time.Duration]string{
		10 * time.Second: "just now",
		5 * time.Minute:  "5 min ago",
		2 * time.Hour:    "2 h ago",
		30 * time.Hour:   "yesterday",
		72 * time.Hour:   "3 days ago",
	} {
		assert.Equal(t, want, FormatAge(now.Add(-age), now))
	}
}
