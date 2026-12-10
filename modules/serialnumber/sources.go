package serialnumber

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Value represents one resolved field value: Key enters the counter key hash
// (when InKey=true), Text is rendered into the serial number.
//
// Uniqueness contract: the dispenser guarantees injectivity strictly within
// each (tenant, dispenser, period, counter-key) space. When business rules
// require globally unique human-readable serial numbers across distinct Key
// values, ContextValueSource implementations MUST maintain a 1-to-1 Key<->Text
// mapping and the owning business table SHOULD enforce a UNIQUE constraint.
type Value struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// CodeSetMember is one static entry in a registered CodeSet.
type CodeSetMember struct {
	Code           string `json:"code"`
	DisplayNameKey string `json:"displayNameKey,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
}

// ValueItem is one entry returned by ListValues.
type ValueItem struct {
	Key            string `json:"key"`
	Text           string `json:"text"`
	DisplayNameKey string `json:"displayNameKey,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
}

// ValuePage is a paginated response from ListValues.
type ValuePage struct {
	Items    []ValueItem `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

// ContextValueSource dynamically resolves field values at issuance time.
type ContextValueSource interface {
	Resolve(ctx context.Context, inputs map[string]string) (Value, error)
}

// ContextValueFunc adapts a function to ContextValueSource.
type ContextValueFunc func(ctx context.Context, inputs map[string]string) (Value, error)

func (f ContextValueFunc) Resolve(ctx context.Context, inputs map[string]string) (Value, error) {
	return f(ctx, inputs)
}

// ListableContextValueSource is an optional extension allowing management UIs
// to search and paginate valid values for a ContextValue source.
type ListableContextValueSource interface {
	ContextValueSource
	List(ctx context.Context, query string, page, pageSize int) (ValuePage, error)
}

// SourceDescriptor describes a registered CodeSet or ContextValue in the catalog.
type SourceDescriptor struct {
	Name           string `json:"name"`
	Kind           string `json:"kind"` // "codeSet" | "contextValue"
	DisplayNameKey string `json:"displayNameKey,omitempty"`
	Listable       bool   `json:"listable"`
}

// Catalog describes available field sources and supported rule options.
type Catalog struct {
	Sources          []SourceDescriptor `json:"sources"`
	DiskKinds        []DiskKind         `json:"diskKinds"`
	Periods          []Period           `json:"periods"`
	OverflowPolicies []OverflowPolicy   `json:"overflowPolicies"`
}

type registeredCodeSet struct {
	name           string
	displayNameKey string
	members        []CodeSetMember
	byCode         map[string]CodeSetMember
}

type registeredContextSource struct {
	name           string
	displayNameKey string
	source         ContextValueSource
}

// ValueSourceRegistry manages CodeSet and ContextValue field sources.
type ValueSourceRegistry struct {
	mu       sync.RWMutex
	codeSets map[string]*registeredCodeSet
	contexts map[string]*registeredContextSource
}

// NewValueSourceRegistry creates an empty ValueSourceRegistry.
func NewValueSourceRegistry() *ValueSourceRegistry {
	return &ValueSourceRegistry{
		codeSets: make(map[string]*registeredCodeSet),
		contexts: make(map[string]*registeredContextSource),
	}
}

// RegisterCodeSet registers a static code table with non-empty unique codes.
func (r *ValueSourceRegistry) RegisterCodeSet(name, displayNameKey string, members []CodeSetMember) error {
	if r == nil {
		return ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" || len(members) == 0 {
		return fmt.Errorf("%w: code set name and members required", ErrInvalid)
	}
	byCode := make(map[string]CodeSetMember, len(members))
	cleaned := make([]CodeSetMember, 0, len(members))
	for _, m := range members {
		m.Code = strings.TrimSpace(m.Code)
		if m.Code == "" {
			return fmt.Errorf("%w: code set %q has empty member code", ErrInvalid, name)
		}
		if _, dup := byCode[m.Code]; dup {
			return fmt.Errorf("%w: code set %q has duplicate member %q", ErrInvalid, name, m.Code)
		}
		byCode[m.Code] = m
		cleaned = append(cleaned, m)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.codeSets[name]; ok {
		return fmt.Errorf("%w: duplicate source %q", ErrInvalid, name)
	}
	if _, ok := r.contexts[name]; ok {
		return fmt.Errorf("%w: duplicate source %q", ErrInvalid, name)
	}
	r.codeSets[name] = &registeredCodeSet{
		name:           name,
		displayNameKey: strings.TrimSpace(displayNameKey),
		members:        cleaned,
		byCode:         byCode,
	}
	return nil
}

// RegisterContextValue registers a runtime ContextValueSource.
func (r *ValueSourceRegistry) RegisterContextValue(name, displayNameKey string, source ContextValueSource) error {
	if r == nil || source == nil {
		return ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: context source name required", ErrInvalid)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.codeSets[name]; ok {
		return fmt.Errorf("%w: duplicate source %q", ErrInvalid, name)
	}
	if _, ok := r.contexts[name]; ok {
		return fmt.Errorf("%w: duplicate source %q", ErrInvalid, name)
	}
	r.contexts[name] = &registeredContextSource{
		name:           name,
		displayNameKey: strings.TrimSpace(displayNameKey),
		source:         source,
	}
	return nil
}

// Has reports whether sourceName is registered as a CodeSet or ContextValue.
func (r *ValueSourceRegistry) Has(sourceName string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.codeSets[sourceName]; ok {
		return true
	}
	_, ok := r.contexts[sourceName]
	return ok
}

// Resolve resolves sourceName using inputs. For CodeSets, inputs[sourceName]
// must match a registered member code.
func (r *ValueSourceRegistry) Resolve(ctx context.Context, sourceName string, inputs map[string]string) (Value, error) {
	if r == nil {
		return Value{}, fmt.Errorf("%w: %s", ErrUnknownSource, sourceName)
	}
	r.mu.RLock()
	cs, isCS := r.codeSets[sourceName]
	cv, isCV := r.contexts[sourceName]
	r.mu.RUnlock()

	if isCS {
		raw := strings.TrimSpace(inputs[sourceName])
		if _, ok := cs.byCode[raw]; !ok {
			return Value{}, fmt.Errorf("%w: value %q is not in code set %q", ErrInvalidValue, raw, sourceName)
		}
		return Value{Key: raw, Text: raw}, nil
	}
	if isCV {
		val, err := cv.source.Resolve(ctx, inputs)
		if err != nil {
			return Value{}, err
		}
		if strings.TrimSpace(val.Text) == "" {
			return Value{}, fmt.Errorf("%w: source %q resolved empty text", ErrInvalidValue, sourceName)
		}
		if strings.TrimSpace(val.Key) == "" {
			val.Key = val.Text
		}
		return val, nil
	}
	return Value{}, fmt.Errorf("%w: %s", ErrUnknownSource, sourceName)
}

// SampleValue returns a deterministic placeholder value used during Validate preview rendering.
func (r *ValueSourceRegistry) SampleValue(sourceName string) string {
	if r != nil {
		r.mu.RLock()
		cs, ok := r.codeSets[sourceName]
		r.mu.RUnlock()
		if ok && len(cs.members) > 0 {
			return cs.members[0].Code
		}
	}
	return strings.ToUpper(sourceName)
}

// ListValues returns a paginated list of values for a CodeSet or ListableContextValueSource.
// pageSize must be between 1 and 100 (defaults to 20 when <= 0).
func (r *ValueSourceRegistry) ListValues(ctx context.Context, sourceName, query string, page, pageSize int) (ValuePage, error) {
	if r == nil {
		return ValuePage{}, fmt.Errorf("%w: %s", ErrUnknownSource, sourceName)
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		return ValuePage{}, fmt.Errorf("%w: pageSize must be between 1 and 100", ErrInvalid)
	}

	r.mu.RLock()
	cs, isCS := r.codeSets[sourceName]
	cv, isCV := r.contexts[sourceName]
	r.mu.RUnlock()

	if isCS {
		q := strings.ToLower(strings.TrimSpace(query))
		filtered := make([]ValueItem, 0, len(cs.members))
		for _, m := range cs.members {
			if q != "" &&
				!strings.Contains(strings.ToLower(m.Code), q) &&
				!strings.Contains(strings.ToLower(m.DisplayName), q) &&
				!strings.Contains(strings.ToLower(m.DisplayNameKey), q) {
				continue
			}
			filtered = append(filtered, ValueItem{
				Key:            m.Code,
				Text:           m.Code,
				DisplayNameKey: m.DisplayNameKey,
				DisplayName:    m.DisplayName,
			})
		}
		total := len(filtered)
		if total == 0 || page-1 > (total-1)/pageSize {
			return ValuePage{
				Items:    []ValueItem{},
				Total:    total,
				Page:     page,
				PageSize: pageSize,
			}, nil
		}
		start := (page - 1) * pageSize
		end := start + min(pageSize, total-start)
		return ValuePage{
			Items:    slices.Clone(filtered[start:end]),
			Total:    total,
			Page:     page,
			PageSize: pageSize,
		}, nil
	}
	if isCV {
		listable, ok := cv.source.(ListableContextValueSource)
		if !ok {
			return ValuePage{}, fmt.Errorf("%w: source %q does not support listing", ErrInvalid, sourceName)
		}
		return listable.List(ctx, query, page, pageSize)
	}
	return ValuePage{}, fmt.Errorf("%w: %s", ErrUnknownSource, sourceName)
}

// Catalog returns all registered sources and rule options in deterministic order.
func (r *ValueSourceRegistry) Catalog() Catalog {
	out := Catalog{
		DiskKinds:        []DiskKind{DiskDigit, DiskAlpha, DiskCustom},
		Periods:          []Period{PeriodYear, PeriodMonth, PeriodDay},
		OverflowPolicies: []OverflowPolicy{OverflowReject, OverflowWrap},
	}
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, cs := range r.codeSets {
		out.Sources = append(out.Sources, SourceDescriptor{
			Name:           cs.name,
			Kind:           "codeSet",
			DisplayNameKey: cs.displayNameKey,
			Listable:       true,
		})
	}
	for _, cv := range r.contexts {
		_, listable := cv.source.(ListableContextValueSource)
		out.Sources = append(out.Sources, SourceDescriptor{
			Name:           cv.name,
			Kind:           "contextValue",
			DisplayNameKey: cv.displayNameKey,
			Listable:       listable,
		})
	}
	sort.Slice(out.Sources, func(i, j int) bool { return out.Sources[i].Name < out.Sources[j].Name })
	return out
}
