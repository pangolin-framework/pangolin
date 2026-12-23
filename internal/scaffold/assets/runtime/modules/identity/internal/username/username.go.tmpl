// Package username owns the storage and lookup rules for Identity identifiers.
package username

import (
	"strings"
	"unicode/utf8"
)

// Valid checks a trimmed name. The Service separately validates its relation to Email.
func Valid(name string) bool {
	return name != "" && len(name) <= 255 && utf8.ValidString(name) && !strings.ContainsAny(name, "\x00\r\n") && name == strings.TrimSpace(name)
}

// Key keeps email-shaped identifiers on the legacy lowercase path in both modes.
func Key(name string, exact bool) string {
	name = strings.TrimSpace(name)
	if exact && !strings.Contains(name, "@") {
		return name
	}
	return strings.ToLower(name)
}
