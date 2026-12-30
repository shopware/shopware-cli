package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShellSingleQuote(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "''", ShellSingleQuote(""))
	assert.Equal(t, "'plain'", ShellSingleQuote("plain"))
	assert.Equal(t, `'it'\''s $HOME'`, ShellSingleQuote("it's $HOME"))
}

func TestShellQuoteArg(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "''", ShellQuoteArg(""))
	assert.Equal(t, "cache:clear", ShellQuoteArg("cache:clear"))
	assert.Equal(t, "/var/www/shop-1_a@b:c,d+e=f%g", ShellQuoteArg("/var/www/shop-1_a@b:c,d+e=f%g"))
	assert.Equal(t, "'with space'", ShellQuoteArg("with space"))
	assert.Equal(t, `'it'\''s'`, ShellQuoteArg("it's"))
	assert.Equal(t, "'semi;colon'", ShellQuoteArg("semi;colon"))
	assert.Equal(t, "'dollar$var'", ShellQuoteArg("dollar$var"))
	assert.Equal(t, `'quote'\''s $(cmd)'`, ShellQuoteArg("quote's $(cmd)"))
}
