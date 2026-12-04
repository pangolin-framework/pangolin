package domain_test

import (
	"encoding/json"
	"errors"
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
