package schema_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
)

func FuzzDecodeStrictAndCompile(f *testing.F) {
	compiled, err := schema.Compile[queryDTO]()
	if err != nil {
		f.Fatalf("Compile: %v", err)
	}
	seeds := []string{
		`{"name":"ok"}`,
		`{"name":"ok","count":2}`,
		`{"name":"a","NAME":"b"}`,
		`{"name":"a","unknown":true}`,
		`null`,
		`{}`,
		`{"name":"a"} {}`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = schema.DecodeStrict[queryDTO](data, 4096)
		_, _ = schema.CanonicalJSONBytes(data)
		_ = schema.ValidateOutput(compiled, data)
	})
}
