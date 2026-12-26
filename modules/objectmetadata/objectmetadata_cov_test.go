package objectmetadata_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	om "github.com/pangolin-framework/pangolin/modules/objectmetadata"
)

func TestObjectMetadataRegistryAndValidationCoverage(t *testing.T) {
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(om.ErrInvalid, &coded) || coded.HTTPStatus() != http.StatusBadRequest || coded.Code() == "" || om.ErrInvalid.Error() == "" {
		t.Fatal("ErrInvalid contract mismatch")
	}
	reg := om.NewRegistry()
	if err := reg.Register(om.NamespaceDefinition{Namespace: "BAD"}); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.Register(om.NamespaceDefinition{Namespace: "app.meta"}); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.Register(om.NamespaceDefinition{
		Namespace: "app.meta",
		AppliesTo: []string{"doc"},
		Keys:      map[string]om.KeyDefinition{"BAD": {Kind: om.KindString}},
	}); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.Register(om.NamespaceDefinition{
		Namespace: "app.meta",
		AppliesTo: []string{"doc"},
		Keys: map[string]om.KeyDefinition{
			"k_str":  {Kind: om.KindString, MaxLength: 5},
			"k_int":  {Kind: om.KindInt},
			"k_bool": {Kind: om.KindBool},
			"k_ts":   {Kind: om.KindRFC3339},
			"k_enum": {Kind: om.KindEnum, Enum: []string{"a", "b"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(om.NamespaceDefinition{Namespace: "app.meta", AppliesTo: []string{"doc"}}); !errors.Is(err, om.ErrConflict) {
		t.Fatal(err)
	}
	if err := reg.Register(om.NamespaceDefinition{
		Namespace:           "app.open",
		AppliesTo:           []string{"doc"},
		AllowUndeclaredKeys: true,
	}); err != nil {
		t.Fatal(err)
	}
	reg.Seal()
	if err := reg.Register(om.NamespaceDefinition{Namespace: "app.late", AppliesTo: []string{"doc"}}); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}

	// ValidateAndNormalize happy & negative paths.
	if _, err := reg.ValidateAndNormalize("other", "app.meta", "k_str", "ok"); !errors.Is(err, om.ErrUnregistered) {
		t.Fatal("AppliesTo mismatch must fail")
	}
	if _, err := reg.ValidateAndNormalize("doc", "missing.ns", "k", "v"); !errors.Is(err, om.ErrUnregistered) {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "undeclared", "v"); !errors.Is(err, om.ErrUnregistered) {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.open", "free_key", "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.open", "free_key", strings.Repeat("x", om.MaxValueLength+1)); !errors.Is(err, om.ErrLimitExceed) {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_str", "toolong"); !errors.Is(err, om.ErrLimitExceed) {
		t.Fatal(err)
	}
	if v, err := reg.ValidateAndNormalize("doc", "app.meta", "k_int", " 42 "); err != nil || v != "42" {
		t.Fatalf("k_int = (%q, %v)", v, err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_int", "nope"); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if v, err := reg.ValidateAndNormalize("doc", "app.meta", "k_bool", "TRUE"); err != nil || v != "true" {
		t.Fatalf("k_bool = (%q, %v)", v, err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_bool", "maybe"); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_ts", "2026-12-25T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_ts", "not-a-time"); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_enum", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ValidateAndNormalize("doc", "app.meta", "k_enum", "c"); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
	if err := om.ValidateObjectID(" padded "); !errors.Is(err, om.ErrInvalid) {
		t.Fatal(err)
	}
}
