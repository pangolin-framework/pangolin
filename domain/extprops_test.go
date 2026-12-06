package domain_test

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
)

type customerEntity struct {
	ID string
	domain.ExtraProperties
}

func TestExtraPropertiesCRUDCloneAndJSON(t *testing.T) {
	var e customerEntity
	var iface domain.HasExtraProperties = &e
	if iface.GetExtraProperties() != &e.ExtraProperties {
		t.Fatal("HasExtraProperties mismatch")
	}
	if e.Has("a") || len(e.Keys()) != 0 || len(e.Map()) != 0 {
		t.Fatal("expected empty")
	}
	if _, ok := e.GetString("a"); ok {
		t.Fatal("expected missing")
	}
	if _, ok := e.GetInt64("a"); ok {
		t.Fatal("expected missing")
	}
	if _, ok := e.GetFloat64("a"); ok {
		t.Fatal("expected missing")
	}
	if _, ok := e.GetBool("a"); ok {
		t.Fatal("expected missing")
	}
	rawEmpty, err := json.Marshal(e.ExtraProperties)
	if err != nil || string(rawEmpty) != "{}" {
		t.Fatalf("empty marshal: %s %v", rawEmpty, err)
	}

	e.Set("name", "Alice")
	e.Set("age", int64(30))
	e.Set("score", 98.5)
	e.Set("vip", true)
	e.Set("nested", map[string]any{"k": []any{"v1"}})
	e.Set("", "ignored")
	e.Set("temp", "x")
	e.Set("temp", nil) // removes
	e.Delete("nonexistent")

	if v, ok := e.GetString("name"); !ok || v != "Alice" {
		t.Fatal("GetString")
	}
	if v, ok := e.GetInt64("age"); !ok || v != 30 {
		t.Fatal("GetInt64")
	}
	if v, ok := e.GetFloat64("score"); !ok || v != 98.5 {
		t.Fatal("GetFloat64")
	}
	if v, ok := e.GetFloat64("age"); !ok || v != 30 {
		t.Fatal("GetFloat64 from int")
	}
	if v, ok := e.GetBool("vip"); !ok || !v {
		t.Fatal("GetBool")
	}
	if len(e.Keys()) != 5 || len(e.Map()) != 5 {
		t.Fatalf("keys: %v", e.Keys())
	}

	// Clone isolation.
	cp := e.Clone()
	cp.Set("name", "Bob")
	if v, _ := e.GetString("name"); v != "Alice" {
		t.Fatal("clone mutated original")
	}

	// JSON round-trip preserves int64 via json.Number.
	raw, err := json.Marshal(e.ExtraProperties)
	if err != nil {
		t.Fatal(err)
	}
	var decoded domain.ExtraProperties
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if v, ok := decoded.GetInt64("age"); !ok || v != 30 {
		t.Fatalf("round-trip int64: %v %v", v, ok)
	}
	if v, ok := decoded.GetFloat64("score"); !ok || v != 98.5 {
		t.Fatalf("round-trip float64: %v %v", v, ok)
	}
	var nullEP domain.ExtraProperties
	if err := json.Unmarshal([]byte("null"), &nullEP); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte("{bad"), &nullEP); err == nil {
		t.Fatal("expected unmarshal error")
	}

	// Numeric coercions across Go int/uint/float types.
	epNum := domain.NewExtraProperties(map[string]any{
		"i":   int(1),
		"i8":  int8(2),
		"i16": int16(3),
		"i32": int32(4),
		"u":   uint(5),
		"u32": uint32(6),
		"u64": uint64(7),
		"f64": float64(8),
		"f32": float32(9.5),
	})
	for _, k := range []string{"i", "i8", "i16", "i32", "u", "u32", "u64", "f64"} {
		if _, ok := epNum.GetInt64(k); !ok {
			t.Fatalf("expected int64 for %s", k)
		}
	}
	if _, ok := epNum.GetFloat64("f32"); !ok {
		t.Fatal("expected float64 for f32")
	}
	var nilEP *domain.ExtraProperties
	nilEP.Set("x", 1)
	nilEP.Delete("x")
}

func TestExtensionManagerValidationDefaultsAndFiltering(t *testing.T) {
	mgr := domain.NewExtensionManager()
	minL, maxL := 2, 10
	minV, maxV := 1.0, 100.0

	if err := mgr.Register("Customer", domain.PropertyDefinition{
		Name:        "tier",
		Type:        domain.PropString,
		Required:    true,
		MinLength:   &minL,
		MaxLength:   &maxL,
		Enum:        []string{"gold", "silver"},
		Default:     "silver",
		ExposeInAPI: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register("Customer", domain.PropertyDefinition{
		Name:        "credit_limit",
		Type:        domain.PropInt64,
		MinValue:    &minV,
		MaxValue:    &maxV,
		ExposeInAPI: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register("Customer", domain.PropertyDefinition{
		Name:        "internal_score",
		Type:        domain.PropFloat,
		MinValue:    &minV,
		MaxValue:    &maxV,
		ExposeInAPI: false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register("Customer", domain.PropertyDefinition{
		Name:        "tax_exempt",
		Type:        domain.PropBool,
		ExposeInAPI: true,
		Validator: func(v any) error {
			if b, _ := v.(bool); b {
				return errors.New("requires approval")
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Invalid registrations.
	badMinL, badMaxL := 10, 2
	badMinV, badMaxV := 10.0, 2.0
	for _, d := range []domain.PropertyDefinition{
		{Name: "", Type: domain.PropString},
		{Name: "x", Type: "bad"},
		{Name: "x", Type: domain.PropString, MinLength: &badMinL, MaxLength: &badMaxL},
		{Name: "x", Type: domain.PropInt64, MinValue: &badMinV, MaxValue: &badMaxV},
		{Name: "x", Type: domain.PropInt64, Default: "not-int"},
		{Name: "tier", Type: domain.PropString}, // duplicate
	} {
		if err := mgr.Register("Customer", d); !errors.Is(err, domain.ErrInvalidExtension) {
			t.Fatalf("expected ErrInvalidExtension for %+v, got %v", d, err)
		}
	}

	// ApplyDefaults + valid validation + FilterAPIProperties.
	props := domain.NewExtraProperties(map[string]any{
		"credit_limit":   50,
		"internal_score": 88.5,
		"tax_exempt":     false,
	})
	mgr.ApplyDefaults("Customer", &props)
	if err := mgr.ValidateExtraProperties("Customer", props); err != nil {
		t.Fatalf("unexpected validation err: %v", err)
	}
	apiOnly := mgr.FilterAPIProperties("Customer", props)
	if !apiOnly.Has("tier") || !apiOnly.Has("credit_limit") || apiOnly.Has("internal_score") {
		t.Fatalf("FilterAPIProperties: %v", apiOnly.Keys())
	}

	// Collect all violation kinds.
	badProps := domain.NewExtraProperties(map[string]any{
		"credit_limit":   200,
		"internal_score": 0.5,
		"tax_exempt":     true,
	})
	err := mgr.ValidateExtraProperties("Customer", badProps)
	var ve *domain.ExtensionValidationError
	if !errors.As(err, &ve) || !errors.Is(err, domain.ErrExtensionValidation) || len(ve.Violations) != 4 {
		t.Fatalf("expected 4 violations, got %v", err)
	}
	if !strings.Contains(ve.Error(), "tier: is required") {
		t.Fatalf("unexpected error text: %s", ve.Error())
	}

	// Type mismatch & length/enum violations.
	badTypes := domain.NewExtraProperties(map[string]any{
		"tier":           "x", // too short
		"credit_limit":   "str",
		"internal_score": "str",
		"tax_exempt":     "not-bool",
	})
	if err := mgr.ValidateExtraProperties("Customer", badTypes); !errors.Is(err, domain.ErrExtensionValidation) {
		t.Fatal(err)
	}
	badEnum := domain.NewExtraProperties(map[string]any{
		"tier":         "platinum",
		"credit_limit": 0,
	})
	if err := mgr.ValidateExtraProperties("Customer", badEnum); !errors.Is(err, domain.ErrExtensionValidation) {
		t.Fatal(err)
	}
	tooLong := domain.NewExtraProperties(map[string]any{
		"tier":           "waytoolongstring",
		"internal_score": 999.0,
	})
	if err := mgr.ValidateExtraProperties("Customer", tooLong); !errors.Is(err, domain.ErrExtensionValidation) {
		t.Fatal(err)
	}

	// Nil manager guards.
	var nilMgr *domain.ExtensionManager
	if err := nilMgr.Register("A", domain.PropertyDefinition{Name: "x", Type: domain.PropString}); !errors.Is(err, domain.ErrInvalidExtension) {
		t.Fatal(err)
	}
	if len(nilMgr.Definitions("A")) != 0 || nilMgr.ValidateExtraProperties("A", props) != nil || len(nilMgr.FilterAPIProperties("A", props).Keys()) != 0 {
		t.Fatal("nil manager")
	}
	nilMgr.ApplyDefaults("A", &props)
}

// --- Regression tests for v0.5.1 audit fixes (EXT-1..EXT-5) ---

func TestExtraPropertiesV051AuditRegressions(t *testing.T) {
	t.Run("EXT-1_AsInt64Float64BoundaryAndUint8Uint16", func(t *testing.T) {
		ep := domain.NewExtraProperties(map[string]any{
			"u8":            uint8(255),
			"u16":           uint16(65535),
			"overflow_f64":  float64(1 << 63), // 9223372036854775808.0 must NOT wrap to MinInt64!
			"min_int64_f64": -9223372036854775808.0,
			"max_safe_f64":  9223372036854774784.0, // 2^63 - 1024
		})
		if v, ok := ep.GetInt64("u8"); !ok || v != 255 {
			t.Fatalf("uint8: got %d %v", v, ok)
		}
		if v, ok := ep.GetInt64("u16"); !ok || v != 65535 {
			t.Fatalf("uint16: got %d %v", v, ok)
		}
		if v, ok := ep.GetInt64("overflow_f64"); ok {
			t.Fatalf("float64(1<<63) must be rejected, got %d", v)
		}
		if v, ok := ep.GetInt64("min_int64_f64"); !ok || v != math.MinInt64 {
			t.Fatalf("min_int64_f64: got %d %v", v, ok)
		}
		if v, ok := ep.GetInt64("max_safe_f64"); !ok || v != 9223372036854774784 {
			t.Fatalf("max_safe_f64: got %d %v", v, ok)
		}
	})

	t.Run("EXT-2_RejectNaNAndInfInFloatAndBounds", func(t *testing.T) {
		ep := domain.NewExtraProperties(map[string]any{
			"f32_nan":  float32(math.NaN()),
			"f32_pinf": float32(math.Inf(1)),
			"f32_ninf": float32(math.Inf(-1)),
			"f64_nan":  math.NaN(),
			"f64_inf":  math.Inf(1),
			"num_nan":  json.Number("NaN"),
			"num_pinf": json.Number("Inf"),
			"num_ninf": json.Number("-Inf"),
		})
		for _, k := range []string{"f32_nan", "f32_pinf", "f32_ninf", "f64_nan", "f64_inf", "num_nan", "num_pinf", "num_ninf"} {
			if v, ok := ep.GetFloat64(k); ok {
				t.Fatalf("%s expected rejected non-finite float, got %v", k, v)
			}
		}

		mgr := domain.NewExtensionManager()
		nanV := math.NaN()
		posInf := math.Inf(1)
		negInf := math.Inf(-1)
		for _, def := range []domain.PropertyDefinition{
			{Name: "a", Type: domain.PropFloat, MinValue: &nanV},
			{Name: "b", Type: domain.PropFloat, MaxValue: &nanV},
			{Name: "c", Type: domain.PropInt64, MinValue: &negInf},
			{Name: "d", Type: domain.PropInt64, MaxValue: &posInf},
		} {
			if err := mgr.Register("Order", def); !errors.Is(err, domain.ErrInvalidExtension) {
				t.Fatalf("expected ErrInvalidExtension for non-finite bound %+v, got %v", def, err)
			}
		}
	})

	t.Run("EXT-3_NormalizedValidatorArgsAndExactLargeInt64Bounds", func(t *testing.T) {
		mgr := domain.NewExtensionManager()
		bound := float64(1 << 53) // 9007199254740992.0 (exact in float64)
		var sawInt64 bool
		var sawFloat64 bool
		if err := mgr.Register("Ledger", domain.PropertyDefinition{
			Name:     "big_id",
			Type:     domain.PropInt64,
			MinValue: &bound,
			MaxValue: &bound,
			Validator: func(v any) error {
				_, ok := v.(int64)
				if !ok {
					return errors.New("expected normalized int64")
				}
				sawInt64 = true
				return nil
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := mgr.Register("Ledger", domain.PropertyDefinition{
			Name: "rate",
			Type: domain.PropFloat,
			Validator: func(v any) error {
				_, ok := v.(float64)
				if !ok {
					return errors.New("expected normalized float64")
				}
				sawFloat64 = true
				return nil
			},
		}); err != nil {
			t.Fatal(err)
		}

		// JSON-decoded json.Number must reach Validator as normalized int64 / float64!
		var exact domain.ExtraProperties
		if err := json.Unmarshal([]byte(`{"big_id":9007199254740992,"rate":1.25}`), &exact); err != nil {
			t.Fatal(err)
		}
		if err := mgr.ValidateExtraProperties("Ledger", exact); err != nil {
			t.Fatalf("exact 2^53 should pass: %v", err)
		}
		if !sawInt64 || !sawFloat64 {
			t.Fatalf("validators did not receive normalized values: int64=%v float64=%v", sawInt64, sawFloat64)
		}

		// 2^53 + 1 must FAIL MaxValue == 2^53 (lossy float64(i) previously rounded it down to 2^53!).
		var above domain.ExtraProperties
		if err := json.Unmarshal([]byte(`{"big_id":9007199254740993}`), &above); err != nil {
			t.Fatal(err)
		}
		if err := mgr.ValidateExtraProperties("Ledger", above); !errors.Is(err, domain.ErrExtensionValidation) {
			t.Fatalf("2^53+1 must fail MaxValue == 2^53, got %v", err)
		}

		// 2^53 - 1 must FAIL MinValue == 2^53.
		var below domain.ExtraProperties
		if err := json.Unmarshal([]byte(`{"big_id":9007199254740991}`), &below); err != nil {
			t.Fatal(err)
		}
		if err := mgr.ValidateExtraProperties("Ledger", below); !errors.Is(err, domain.ErrExtensionValidation) {
			t.Fatalf("2^53-1 must fail MinValue == 2^53, got %v", err)
		}
	})

	t.Run("EXT-4_DeepCloneTypedSlicesMapsAndPropertyDefinitions", func(t *testing.T) {
		tags := []string{"a", "b"}
		matrix := [][]string{{"x"}}
		nestedMap := map[string][]string{"k": {"v1"}, "nilVal": nil}
		var nilSlice []string
		var nilMap map[string]int

		ep := domain.NewExtraProperties(map[string]any{
			"tags":      tags,
			"matrix":    matrix,
			"nestedMap": nestedMap,
			"nilSlice":  nilSlice,
			"nilMap":    nilMap,
			"anyNil":    []any{nil, "ok"},
		})
		// Mutate originals!
		tags[0] = "MUTATED"
		matrix[0][0] = "MUTATED"
		nestedMap["k"][0] = "MUTATED"
		nestedMap["extra"] = []string{"added"}

		gotTags, _ := ep.Get("tags")
		if gotTags.([]string)[0] != "a" {
			t.Fatalf("typed slice was not deep-copied: %v", gotTags)
		}
		gotMatrix, _ := ep.Get("matrix")
		if gotMatrix.([][]string)[0][0] != "x" {
			t.Fatalf("nested typed slice was not deep-copied: %v", gotMatrix)
		}
		gotMap, _ := ep.Get("nestedMap")
		if gotMap.(map[string][]string)["k"][0] != "v1" || len(gotMap.(map[string][]string)) != 2 {
			t.Fatalf("typed map was not deep-copied: %v", gotMap)
		}
		// Mutate returned Get copy -> must not affect stored value!
		gotTags.([]string)[0] = "MUTATED_GET"
		gotTags2, _ := ep.Get("tags")
		if gotTags2.([]string)[0] != "a" {
			t.Fatalf("Get return mutation leaked into ExtraProperties: %v", gotTags2)
		}

		// PropertyDefinition deep clone on Register and Definitions().
		mgr := domain.NewExtensionManager()
		minL, maxL := 2, 5
		enum := []string{"gold", "silver"}
		if err := mgr.Register("Member", domain.PropertyDefinition{
			Name:      "level",
			Type:      domain.PropString,
			MinLength: &minL,
			MaxLength: &maxL,
			Enum:      enum,
			Default:   "gold",
		}); err != nil {
			t.Fatal(err)
		}
		minL = 99
		maxL = 1
		enum[0] = "MUTATED"

		defs := mgr.Definitions("Member")
		if len(defs) != 1 || *defs[0].MinLength != 2 || *defs[0].MaxLength != 5 || defs[0].Enum[0] != "gold" {
			t.Fatalf("Register did not clone PropertyDefinition: %+v", defs)
		}
		*defs[0].MinLength = 77
		defs[0].Enum[0] = "MUTATED_OUT"

		defs2 := mgr.Definitions("Member")
		if *defs2[0].MinLength != 2 || defs2[0].Enum[0] != "gold" {
			t.Fatalf("Definitions() did not clone PropertyDefinition: %+v", defs2)
		}
	})

	t.Run("EXT-5_TrimDropNilAndRejectTrailingJSON", func(t *testing.T) {
		var nilEP *domain.ExtraProperties
		if err := nilEP.UnmarshalJSON([]byte(`{"a":1}`)); !errors.Is(err, domain.ErrInvalidExtension) {
			t.Fatalf("nil UnmarshalJSON expected ErrInvalidExtension, got %v", err)
		}

		ep := domain.NewExtraProperties(map[string]any{
			"  trimmed  ": "ok",
			"   ":         "drop-empty",
			"drop_nil":    nil,
		})
		if len(ep.Keys()) != 1 || !ep.Has("trimmed") || ep.Has("drop_nil") {
			t.Fatalf("NewExtraProperties normalization failed: %v", ep.Keys())
		}
		epAllDropped := domain.NewExtraProperties(map[string]any{"": "x", "y": nil})
		if len(epAllDropped.Keys()) != 0 {
			t.Fatalf("expected empty after dropping invalid entries, got %v", epAllDropped.Keys())
		}

		var u domain.ExtraProperties
		if err := u.UnmarshalJSON([]byte(`{"  k  ":"v","   ":"drop","n":null}`)); err != nil {
			t.Fatal(err)
		}
		if v, ok := u.GetString("k"); !ok || v != "v" || len(u.Keys()) != 1 {
			t.Fatalf("UnmarshalJSON normalization failed: keys=%v v=%q", u.Keys(), v)
		}
		if err := u.UnmarshalJSON([]byte(`{}`)); err != nil || len(u.Keys()) != 0 {
			t.Fatalf("empty object UnmarshalJSON failed: %v %v", err, u.Keys())
		}
		if err := u.UnmarshalJSON([]byte(`{"n":null}`)); err != nil || len(u.Keys()) != 0 {
			t.Fatalf("all-nil object UnmarshalJSON failed: %v %v", err, u.Keys())
		}
		for _, trailing := range []string{`{"a":1} garbage`, `{"a":1}{"b":2}`} {
			if err := u.UnmarshalJSON([]byte(trailing)); err == nil {
				t.Fatalf("expected error for trailing JSON %q", trailing)
			}
		}
	})
}
