package system

import "strings"

const shellSafeChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"

// ShellSingleQuote wraps s in POSIX sh single quotes so every character is
// interpreted literally.
func ShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ShellQuoteArg quotes s for POSIX sh only when it is empty or contains
// characters outside a conservative safe set, keeping common arguments readable.
func ShellQuoteArg(s string) string {
	if s == "" {
		return "''"
	}

	if strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune(shellSafeChars, r) }) == -1 {
		return s
	}

	return ShellSingleQuote(s)
}
