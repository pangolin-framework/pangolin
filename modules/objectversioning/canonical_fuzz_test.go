package objectversioning

import (
	"testing"
)

// FuzzCanonicalizeAndDiff verifies Canonicalize idempotence and Diff soundness
// over arbitrary JSON payloads and CollectionKey rules.
func FuzzCanonicalizeAndDiff(f *testing.F) {
	f.Add(`{"a":1,"b":[1,2,3]}`, `{"b":[1,2,3],"a":1.0}`)
	f.Add(`{"items":[{"id":"2","v":1},{"id":"1","v":2}]}`, `{"items":[{"id":"1","v":2},{"id":"2","v":1}]}`)
	f.Add(`{"x":1e2,"y":-0.0}`, `{"y":0,"x":100}`)
	f.Add(`{"orders":[{"items":[{"id":1},{"id":"1"}]}]}`, `{"orders":[{"items":[{"id":"1"},{"id":1}]}]}`)
	f.Add(`{"a":1}{"trailing":2}`, `{}`)
	f.Add(`null`, `[]`)

	rules := []CollectionKeyRule{
		CollectionKey("/items", "id"),
		CollectionKey("/orders/*/items", "id"),
	}

	f.Fuzz(func(t *testing.T, rawA, rawB string) {
		canonA, hashA, errA := Canonicalize(rawA, rules...)
		if errA == nil {
			// Property 1: Canonicalize must be idempotent.
			canonA2, hashA2, errA2 := Canonicalize(canonA, rules...)
			if errA2 != nil {
				t.Fatalf("re-canonicalizing canonical output failed: %v (canon=%s)", errA2, canonA)
			}
			if canonA != canonA2 || hashA != hashA2 {
				t.Fatalf("Canonicalize not idempotent: %q (%s) != %q (%s)", canonA, hashA, canonA2, hashA2)
			}
			// Property 2: Diff(a, a) must always produce 0 operations.
			selfOps, errSelf := Diff(canonA, canonA, rules...)
			if errSelf != nil {
				t.Fatalf("Diff(a, a) failed: %v", errSelf)
			}
			if len(selfOps) != 0 {
				t.Fatalf("Diff(a, a) returned %d ops: %+v", len(selfOps), selfOps)
			}
		}

		canonB, hashB, errB := Canonicalize(rawB, rules...)
		if errA == nil && errB == nil {
			ops, err := Diff(canonA, canonB, rules...)
			if err != nil {
				t.Fatalf("Diff(canonA, canonB) failed: %v", err)
			}
			if hashA == hashB && len(ops) != 0 {
				t.Fatalf("identical canonical hashes produced non-empty diff: %+v", ops)
			}
		}
	})
}
