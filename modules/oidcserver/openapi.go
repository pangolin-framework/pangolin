package oidcserver

import (
	"bytes"
	_ "embed"
)

//go:embed admin.v1.openapi.json
var adminDocument []byte

// AdminOpenAPI returns a private copy of the versioned management contract.
// The host decides whether and where the document is served.
func AdminOpenAPI() []byte { return bytes.Clone(adminDocument) }
