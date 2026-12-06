package objectversioning

import "testing"

func BenchmarkCanonicalizeAndDiff(b *testing.B) {
	fromDoc := `{"id":"doc-1","total":100.00,"items":[{"id":"b","qty":2},{"id":"a","qty":1}]}`
	toDoc := `{"id":"doc-1","total":120.5,"items":[{"id":"a","qty":3},{"id":"c","qty":4}]}`
	rule := CollectionKey("/items", "id")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := Canonicalize(fromDoc, rule); err != nil {
			b.Fatal(err)
		}
		if _, err := Diff(fromDoc, toDoc, rule); err != nil {
			b.Fatal(err)
		}
	}
}
