package mcp_test

import (
	"testing"

	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
)

func FuzzCursorAndSSRF(f *testing.F) {
	seeds := []string{
		"https://example.com/mcp",
		"http://127.0.0.1/mcp",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]/mcp",
		"https://[fe80::1%25eth0]/mcp",
		"ftp://example.com/file",
		"https://user:pass@example.com/mcp",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_ = pmcp.ValidateTargetURL(raw, false, false)
		_ = pmcp.ValidateTargetURL(raw, true, false)
	})
}
