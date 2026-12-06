package domain

import (
	"encoding/json"
	"math"
	"testing"
)

// FuzzExtraPropertiesJSONAndValidate exercises UnmarshalJSON, MarshalJSON,
// Clone, and ExtensionManager validation against arbitrary JSON inputs.
func FuzzExtraPropertiesJSONAndValidate(f *testing.F) {
	f.Add([]byte(`{"count":42,"ratio":3.14,"flag":true,"name":"ok","tags":["a","b"]}`))
	f.Add([]byte(`{"count":9223372036854775807}`))
	f.Add([]byte(`{"count":9223372036854775808}`))
	f.Add([]byte(`{"ratio":1e309}`))
	f.Add([]byte(`{"count":1}{"extra":2}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`{"   ":"blank"}`))

	mgr := NewExtensionManager()
	minInt := float64(-1000)
	maxInt := float64(9007199254740992)
	maxLen := 64
	_ = mgr.Register("doc", PropertyDefinition{Name: "count", Type: PropInt64, MinValue: &minInt, MaxValue: &maxInt, ExposeInAPI: true})
	_ = mgr.Register("doc", PropertyDefinition{Name: "ratio", Type: PropFloat, ExposeInAPI: true})
	_ = mgr.Register("doc", PropertyDefinition{Name: "flag", Type: PropBool, ExposeInAPI: true})
	_ = mgr.Register("doc", PropertyDefinition{Name: "name", Type: PropString, MaxLength: &maxLen, ExposeInAPI: true})
	_ = mgr.Register("doc", PropertyDefinition{Name: "kind", Type: PropString, Enum: []string{"a", "b"}, ExposeInAPI: true})

	f.Fuzz(func(t *testing.T, data []byte) {
		var props ExtraProperties
		if err := json.Unmarshal(data, &props); err != nil {
			return
		}
		// Clone must never panic and must produce an independent copy.
		cloned := props.Clone()
		_ = mgr.ValidateExtraProperties("doc", cloned)
		filtered := mgr.FilterAPIProperties("doc", cloned)

		// If validation succeeds, float64 values must never be NaN or Inf,
		// and re-marshaling + re-unmarshaling must succeed cleanly.
		if err := mgr.ValidateExtraProperties("doc", props); err == nil {
			if v, ok := props.GetFloat64("ratio"); ok && (math.IsNaN(v) || math.IsInf(v, 0)) {
				t.Fatalf("validated float64 contains NaN/Inf: %v", v)
			}
			raw, err := json.Marshal(filtered)
			if err != nil {
				t.Fatalf("Marshal validated ExtraProperties failed: %v", err)
			}
			var roundTrip ExtraProperties
			if err := json.Unmarshal(raw, &roundTrip); err != nil {
				t.Fatalf("Unmarshal round-trip failed: %v (raw=%s)", err, raw)
			}
		}
	})
}
