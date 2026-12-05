// Package serialnumber implements a tenant-configurable mechanical odometer
// serial number dispenser with structured segments, OverflowTiers same-width
// and multi-width expansion, static pairwise disjointness proofs, capacity
// warning events, flattened platform/settings whole-tree layer replacement,
// and atomic UOW sequence allocation.
package serialnumber

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/security/policy"
)

const (
	PermissionRead   = "serialnumber.read"
	PermissionManage = "serialnumber.manage"
)

// RegisterPermissions declares serialnumber management permissions.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "serialnumber",
		DisplayName: "Serial Numbers",
		Description: "Configure and inspect tenant serial number dispensers.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionRead,
		Group:       "serialnumber",
		DisplayName: "Read Serial Number Dispensers",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "serialnumber",
		Parent:      PermissionRead,
		DisplayName: "Manage Serial Number Dispensers",
	})
	return nil
}

var (
	ErrInvalid       = snErr{code: "SERIALNUMBER_INVALID", status: http.StatusBadRequest}
	ErrNotFound      = snErr{code: "SERIALNUMBER_NOT_FOUND", status: http.StatusNotFound}
	ErrOverflow      = snErr{code: "SERIALNUMBER_OVERFLOW", status: http.StatusConflict}
	ErrBoundary      = snErr{code: "SERIALNUMBER_UOW_REQUIRED", status: http.StatusInternalServerError}
	ErrUnknownSource = snErr{code: "SERIALNUMBER_UNKNOWN_SOURCE", status: http.StatusBadRequest}
	ErrInvalidValue  = snErr{code: "SERIALNUMBER_INVALID_VALUE", status: http.StatusBadRequest}
)

type snErr struct {
	code   string
	status int
}

func (e snErr) Error() string   { return e.code }
func (e snErr) Code() string    { return e.code }
func (e snErr) HTTPStatus() int { return e.status }

// Period controls counter reset cadence.
type Period string

const (
	PeriodYear  Period = "year"
	PeriodMonth Period = "month"
	PeriodDay   Period = "day"
)

func (p *Period) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "year":
		*p = PeriodYear
	case "month":
		*p = PeriodMonth
	case "day":
		*p = PeriodDay
	default:
		return fmt.Errorf("%w: invalid period %q", ErrInvalid, raw)
	}
	return nil
}

// OverflowPolicy defines behavior when EffectiveCapacity is exhausted.
type OverflowPolicy string

const (
	OverflowReject OverflowPolicy = "reject"
	OverflowWrap   OverflowPolicy = "wrap"
)

func (p *OverflowPolicy) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "reject":
		*p = OverflowReject
	case "wrap":
		*p = OverflowWrap
	default:
		return fmt.Errorf("%w: invalid overflowPolicy %q", ErrInvalid, raw)
	}
	return nil
}

// DiskKind specifies the symbol alphabet of a mechanical odometer wheel.
type DiskKind string

const (
	DiskDigit  DiskKind = "digit"
	DiskAlpha  DiskKind = "alpha"
	DiskCustom DiskKind = "custom"
)

func (k *DiskKind) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "digit":
		*k = DiskDigit
	case "alpha":
		*k = DiskAlpha
	case "custom":
		*k = DiskCustom
	default:
		return fmt.Errorf("%w: invalid disk kind %q", ErrInvalid, raw)
	}
	return nil
}

// SegmentType identifies one of the four serial number segment kinds.
type SegmentType string

const (
	SegmentLiteral SegmentType = "literal"
	SegmentDate    SegmentType = "date"
	SegmentField   SegmentType = "field"
	SegmentDisk    SegmentType = "disk"
)

// Segment is a discriminated union representing a Literal, Date, Field, or Disk
// segment. Custom JSON unmarshaling accepts "type" at any key position and
// case-insensitive camelCase enum values.
type Segment struct {
	Type    SegmentType `json:"type"`
	Value   string      `json:"value,omitempty"`   // literal
	Format  string      `json:"format,omitempty"`  // date
	Source  string      `json:"source,omitempty"`  // field
	InKey   bool        `json:"inKey,omitempty"`   // field
	Kind    DiskKind    `json:"kind,omitempty"`    // disk
	Symbols []string    `json:"symbols,omitempty"` // disk (custom)
}

func LiteralSegment(v string) Segment {
	return Segment{Type: SegmentLiteral, Value: v}
}

func DateSegment(format string) Segment {
	return Segment{Type: SegmentDate, Format: format}
}

func FieldSegment(source string, inKey bool) Segment {
	return Segment{Type: SegmentField, Source: source, InKey: inKey}
}

func DiskSegment(kind DiskKind, symbols ...string) Segment {
	return Segment{Type: SegmentDisk, Kind: kind, Symbols: symbols}
}

func (s *Segment) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var typeVal string
	for k, v := range raw {
		if strings.EqualFold(k, "type") {
			if err := json.Unmarshal(v, &typeVal); err != nil {
				return fmt.Errorf("%w: invalid segment type", ErrInvalid)
			}
			break
		}
	}
	if strings.TrimSpace(typeVal) == "" {
		return fmt.Errorf("%w: segment missing type", ErrInvalid)
	}
	out := Segment{}
	switch strings.ToLower(strings.TrimSpace(typeVal)) {
	case "literal":
		out.Type = SegmentLiteral
	case "date":
		out.Type = SegmentDate
	case "field":
		out.Type = SegmentField
	case "disk":
		out.Type = SegmentDisk
	default:
		return fmt.Errorf("%w: unknown segment type %q", ErrInvalid, typeVal)
	}
	for k, v := range raw {
		switch strings.ToLower(k) {
		case "type":
		case "value":
			if err := json.Unmarshal(v, &out.Value); err != nil {
				return err
			}
		case "format":
			if err := json.Unmarshal(v, &out.Format); err != nil {
				return err
			}
		case "source":
			if err := json.Unmarshal(v, &out.Source); err != nil {
				return err
			}
		case "inkey", "in_key":
			if err := json.Unmarshal(v, &out.InKey); err != nil {
				return err
			}
		case "kind":
			if err := json.Unmarshal(v, &out.Kind); err != nil {
				return err
			}
		case "symbols":
			if err := json.Unmarshal(v, &out.Symbols); err != nil {
				return err
			}
		}
	}
	*s = out
	return nil
}

// DiskSpec defines one wheel inside an OverflowTier.
type DiskSpec struct {
	Kind    DiskKind `json:"kind"`
	Symbols []string `json:"symbols,omitempty"`
}

// OverflowTier defines an ordered fallback odometer wheel bank invoked once
// prior tiers are exhausted.
type OverflowTier struct {
	Disks []DiskSpec `json:"disks"`
}

// Definition is a complete serial number dispenser rule stored in settings.
type Definition struct {
	Name              string         `json:"name"`
	DisplayName       string         `json:"displayName,omitempty"`
	Segments          []Segment      `json:"segments"`
	Period            *Period        `json:"period,omitempty"`
	Start             string         `json:"start,omitempty"`
	OverflowPolicy    OverflowPolicy `json:"overflowPolicy,omitempty"`
	OverflowTiers     []OverflowTier `json:"overflowTiers,omitempty"`
	WarningThresholds []int          `json:"warningThresholds,omitempty"`
	TierEpoch         int            `json:"tierEpoch,omitempty"`
}

// DispenserOrigin reports whether a tenant owns, inherits, or overrides a dispenser.
type DispenserOrigin string

const (
	OriginOwn        DispenserOrigin = "own"
	OriginInherited  DispenserOrigin = "inherited"
	OriginOverridden DispenserOrigin = "overridden"
)

// DispenserView enriches Definition with origin and calculated capacity metadata.
type DispenserView struct {
	Definition        Definition      `json:"definition"`
	Origin            DispenserOrigin `json:"origin"`
	Capacity          int64           `json:"capacity"`
	EffectiveCapacity int64           `json:"effectiveCapacity"`
	StructureHash     string          `json:"structureHash"`
}

// ValidationError describes one structured rule validation issue.
type ValidationError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// TierBoundarySample previews the exact transition across an OverflowTier boundary.
type TierBoundarySample struct {
	FromTier  int    `json:"fromTier"`
	ToTier    int    `json:"toTier"`
	LastCode  string `json:"lastCode"`
	FirstCode string `json:"firstCode"`
}

// ValidationReport is returned by Validate and POST /serial-numbers/validate.
type ValidationReport struct {
	Valid               bool                 `json:"valid"`
	Errors              []ValidationError    `json:"errors,omitempty"`
	Capacity            int64                `json:"capacity"`
	EffectiveCapacity   int64                `json:"effectiveCapacity"`
	StructureHash       string               `json:"structureHash,omitempty"`
	StartSamples        []string             `json:"startSamples,omitempty"`
	TierBoundarySamples []TierBoundarySample `json:"tierBoundarySamples,omitempty"`
}

// CapacityWarningEvent is enqueued into events/local when Next/NextBatch
// crosses one of the dispenser's configured WarningThresholds.
type CapacityWarningEvent struct {
	Dispenser         string `json:"dispenser"`
	TenantID          string `json:"tenantId"`
	Used              int64  `json:"used"`
	EffectiveCapacity int64  `json:"effectiveCapacity"`
	Percent           int    `json:"percent"`
	TierIndex         int    `json:"tierIndex"`
}
