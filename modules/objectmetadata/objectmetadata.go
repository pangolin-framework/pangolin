// Package objectmetadata implements FK-free, non-owner external metadata
// attached to polymorphic string object IDs without mutating target aggregate
// versions, UpdatedAt timestamps, or domain events.
package objectmetadata

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	MaxObjectIDLength = 128
	MaxValueLength    = 500
	DefaultMaxKeys    = 64
	DefaultMaxBatch   = 100
)

var (
	dottedNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$`)
	sqlIdentRe   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.]*$`)
)

var (
	ErrInvalid      = metaErr{code: "OBJECTMETADATA_INVALID", status: http.StatusBadRequest}
	ErrConflict     = metaErr{code: "OBJECTMETADATA_CONFLICT", status: http.StatusConflict}
	ErrNotFound     = metaErr{code: "OBJECTMETADATA_NOT_FOUND", status: http.StatusNotFound}
	ErrLimitExceed  = metaErr{code: "OBJECTMETADATA_LIMIT_EXCEEDED", status: http.StatusUnprocessableEntity}
	ErrUnregistered = metaErr{code: "OBJECTMETADATA_UNREGISTERED", status: http.StatusBadRequest}
)

type metaErr struct {
	code   string
	status int
}

func (e metaErr) Error() string   { return e.code }
func (e metaErr) Code() string    { return e.code }
func (e metaErr) HTTPStatus() int { return e.status }

// ValueKind defines the validation/normalization rule for a declared key.
type ValueKind string

const (
	KindString  ValueKind = "string"
	KindInt     ValueKind = "int"
	KindBool    ValueKind = "bool"
	KindRFC3339 ValueKind = "rfc3339"
	KindEnum    ValueKind = "enum"
)

// KeyDefinition declares validation rules for one metadata key.
type KeyDefinition struct {
	Key       string
	Kind      ValueKind
	MaxLength int
	Enum      []string
}

// NamespaceDefinition declares governance rules for one metadata namespace.
type NamespaceDefinition struct {
	Namespace           string
	AppliesTo           []string
	AllowUndeclaredKeys bool
	MaxKeysPerObject    int
	MaxBatchSize        int
	Keys                map[string]KeyDefinition
}

// Entry represents one persisted metadata key-value entry.
type Entry struct {
	TenantID   string    `json:"tenant_id"`
	ScopeKind  string    `json:"scope_kind"`
	ScopeID    string    `json:"scope_id"`
	ObjectType string    `json:"object_type"`
	ObjectID   string    `json:"object_id"`
	Namespace  string    `json:"namespace"`
	Key        string    `json:"key"`
	Value      string    `json:"value"`
	UpdatedBy  string    `json:"updated_by,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// UsageStat summarizes row counts per (namespace, key) and flags keys removed
// from current configuration.
type UsageStat struct {
	Namespace  string `json:"namespace"`
	Key        string `json:"key"`
	Count      int64  `json:"count"`
	Undeclared bool   `json:"undeclared"`
}

// Store persists metadata entries without touching target aggregate tables.
type Store interface {
	Set(ctx context.Context, objectType, objectID, namespace, key, value string) error
	SetBatch(ctx context.Context, objectType, objectID, namespace string, kv map[string]string) error
	Get(ctx context.Context, objectType, objectID, namespace, key string) (Entry, bool, error)
	Delete(ctx context.Context, objectType, objectID, namespace, key string) error
	ListForObject(ctx context.Context, objectType, objectID string, namespaces ...string) ([]Entry, error)
	BatchLookup(ctx context.Context, objectType string, objectIDs []string, namespaces ...string) (map[string][]Entry, error)
	ListByNamespace(ctx context.Context, objectType, namespace string, limit, offset int) ([]Entry, error)
	GetUsage(ctx context.Context, objectType string) ([]UsageStat, error)
	PurgeOrphans(ctx context.Context, objectType string, existingIDs []string) (int64, error)
}

// ValidDottedName checks strict lowercase dotted identifier syntax.
func ValidDottedName(s string) bool {
	return len(s) > 0 && len(s) <= 128 && dottedNameRe.MatchString(s)
}

// ValidateObjectID enforces the polymorphic string ID contract (non-empty,
// no leading/trailing whitespace, <= 128 chars).
func ValidateObjectID(id string) error {
	if id == "" || len(id) > MaxObjectIDLength || strings.TrimSpace(id) != id {
		return fmt.Errorf("%w: invalid object_id", ErrInvalid)
	}
	return nil
}

// Registry validates and seals declared metadata namespaces at startup.
type Registry struct {
	sealed bool
	defs   map[string]NamespaceDefinition
}

// NewRegistry creates an unsealed Namespace Registry.
func NewRegistry() *Registry { return &Registry{defs: map[string]NamespaceDefinition{}} }

// Register adds a namespace definition before Seal.
func (r *Registry) Register(def NamespaceDefinition) error {
	if r == nil || r.sealed {
		return ErrInvalid
	}
	if !ValidDottedName(def.Namespace) {
		return fmt.Errorf("%w: invalid namespace %q", ErrInvalid, def.Namespace)
	}
	if _, dup := r.defs[def.Namespace]; dup {
		return fmt.Errorf("%w: duplicate namespace %q", ErrConflict, def.Namespace)
	}
	if len(def.AppliesTo) == 0 {
		return fmt.Errorf("%w: namespace %q requires AppliesTo", ErrInvalid, def.Namespace)
	}
	if def.MaxKeysPerObject <= 0 {
		def.MaxKeysPerObject = DefaultMaxKeys
	}
	if def.MaxBatchSize <= 0 {
		def.MaxBatchSize = DefaultMaxBatch
	}
	keysCopy := make(map[string]KeyDefinition, len(def.Keys))
	for k, kd := range def.Keys {
		if !ValidDottedName(k) {
			return fmt.Errorf("%w: invalid key %q in %q", ErrInvalid, k, def.Namespace)
		}
		if kd.Key == "" {
			kd.Key = k
		}
		if kd.Kind == "" {
			kd.Kind = KindString
		}
		if kd.Kind == KindEnum && len(kd.Enum) == 0 {
			return fmt.Errorf("%w: enum key %q requires Enum values", ErrInvalid, k)
		}
		if kd.MaxLength <= 0 || kd.MaxLength > MaxValueLength {
			kd.MaxLength = MaxValueLength
		}
		kd.Enum = slices.Clone(kd.Enum)
		keysCopy[k] = kd
	}
	def.AppliesTo = slices.Clone(def.AppliesTo)
	def.Keys = keysCopy
	r.defs[def.Namespace] = def
	return nil
}

// Seal freezes the registry so runtime reads require no locks.
func (r *Registry) Seal() error {
	if r == nil {
		return ErrInvalid
	}
	r.sealed = true
	return nil
}

// Lookup returns a namespace definition if declared.
func (r *Registry) Lookup(namespace string) (NamespaceDefinition, bool) {
	if r == nil {
		return NamespaceDefinition{}, false
	}
	def, ok := r.defs[namespace]
	return def, ok
}

// ValidateAndNormalize checks object_type, namespace, key, and value rules.
func (r *Registry) ValidateAndNormalize(objectType, namespace, key, value string) (string, error) {
	if !ValidDottedName(objectType) || !ValidDottedName(namespace) || !ValidDottedName(key) {
		return "", ErrInvalid
	}
	if len(value) > MaxValueLength {
		return "", fmt.Errorf("%w: value exceeds %d bytes", ErrLimitExceed, MaxValueLength)
	}
	def, ok := r.defs[namespace]
	if !ok {
		return "", fmt.Errorf("%w: namespace %q", ErrUnregistered, namespace)
	}
	if !slices.Contains(def.AppliesTo, objectType) {
		return "", fmt.Errorf("%w: namespace %q does not apply to %q", ErrUnregistered, namespace, objectType)
	}
	kd, declared := def.Keys[key]
	if !declared {
		if !def.AllowUndeclaredKeys {
			return "", fmt.Errorf("%w: undeclared key %q in %q", ErrUnregistered, key, namespace)
		}
		return value, nil
	}
	if len(value) > kd.MaxLength {
		return "", fmt.Errorf("%w: value exceeds key max length %d", ErrLimitExceed, kd.MaxLength)
	}
	switch kd.Kind {
	case KindString:
		return value, nil
	case KindInt:
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return "", fmt.Errorf("%w: key %q expects int", ErrInvalid, key)
		}
		return strconv.FormatInt(n, 10), nil
	case KindBool:
		b, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("%w: key %q expects bool", ErrInvalid, key)
		}
		return strconv.FormatBool(b), nil
	case KindRFC3339:
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("%w: key %q expects RFC3339", ErrInvalid, key)
		}
		return t.UTC().Format(time.RFC3339), nil
	case KindEnum:
		if !slices.Contains(kd.Enum, value) {
			return "", fmt.Errorf("%w: key %q value not in enum", ErrInvalid, key)
		}
		return value, nil
	default:
		return "", ErrInvalid
	}
}

// ExistsSubquery renders a dialect-neutral single-SQL EXISTS predicate linking
// a business table's objectIDExpr to an exact metadata (namespace, key, value)
// match under owner. Returned placeholders start at startArgIndex (1-based).
func ExistsSubquery(d dbport.Dialect, owner scope.ScopeRef, objectType, objectIDExpr, namespace, key, value string, startArgIndex int) (string, []any, error) {
	if err := scope.Validate(owner); err != nil {
		return "", nil, err
	}
	if !ValidDottedName(objectType) || !ValidDottedName(namespace) || !ValidDottedName(key) {
		return "", nil, ErrInvalid
	}
	if !sqlIdentRe.MatchString(objectIDExpr) || len(value) > MaxValueLength || startArgIndex < 1 {
		return "", nil, ErrInvalid
	}
	de := d.Effective()
	tbl := de.Table("pangolin_objectmetadata", "entries")
	i := startArgIndex
	clause := fmt.Sprintf(
		"EXISTS (SELECT 1 FROM %s om WHERE om.tenant_id = %s AND om.scope_kind = %s AND om.scope_id = %s AND om.object_type = %s AND om.object_id = %s AND om.namespace = %s AND om.meta_key = %s AND om.meta_value = %s)",
		tbl, de.Placeholder(i), de.Placeholder(i+1), de.Placeholder(i+2),
		de.Placeholder(i+3), objectIDExpr, de.Placeholder(i+4), de.Placeholder(i+5), de.Placeholder(i+6),
	)
	args := []any{owner.TenantID, owner.Kind, owner.ID, objectType, namespace, key, value}
	return clause, args, nil
}
