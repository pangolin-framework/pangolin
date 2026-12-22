package aitools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/pangolin-framework/pangolin/modules/aitools/schema"
)

type registeredEntry struct {
	descriptor      ToolDescriptor
	entryCheck      func(context.Context) error
	invokeManaged   func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, func(context.Context) error, error)
	invokeSelf      func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, error)
	decodeAndDigest func(rawArgs []byte, maxBytes int64) (canonicalArgs []byte, err error)
	externalSource  ExternalToolSource
}

// Registry accumulates Operation-First tool definitions before sealing them into
// an immutable Catalog at startup.
type Registry struct {
	mu      sync.Mutex
	sealed  bool
	entries map[string]registeredEntry
	order   []string
	err     error
}

// NewRegistry creates an empty tool Registry.
func NewRegistry() *Registry {
	return &Registry{entries: map[string]registeredEntry{}}
}

// SealOption configures catalog sealing checks.
type SealOption func(*sealOptions)

type sealOptions struct {
	idempotencyOpMapping map[string]string
}

// WithIdempotencyOpMapping explicitly maps a command's IdempotencyOp to its
// authorized tool Permission when the two names intentionally differ.
func WithIdempotencyOpMapping(mapping map[string]string) SealOption {
	return func(o *sealOptions) {
		o.idempotencyOpMapping = maps.Clone(mapping)
	}
}

// RegisterQuery validates and registers a typed QueryDef.
func RegisterQuery[In, Out any](r *Registry, def QueryDef[In, Out]) error {
	if r == nil {
		return fmt.Errorf("%w: nil registry", ErrInvalid)
	}
	if !validToolName(def.Name) || !validSemVer(def.Version) || strings.TrimSpace(def.Description) == "" ||
		strings.TrimSpace(def.Permission) == "" || !def.ExecutionMode.Valid() || !def.RiskLevel.Valid() ||
		def.Handler == nil || def.Exposure == 0 {
		return fmt.Errorf("%w: invalid query definition %q", ErrInvalid, def.Name)
	}
	if def.RiskLevel != RiskReadOnly {
		return fmt.Errorf("%w: query %q must use RiskReadOnly", ErrInvalid, def.Name)
	}
	scopeKinds, err := normalizeScopeKinds(def.AllowedScopeKinds)
	if err != nil {
		return err
	}
	inSchema, err := schema.Compile[In]()
	if err != nil {
		return fmt.Errorf("%w: query %q input schema: %w", ErrInvalid, def.Name, err)
	}
	outSchema, err := schema.Compile[Out]()
	if err != nil {
		return fmt.Errorf("%w: query %q output schema: %w", ErrInvalid, def.Name, err)
	}
	hash := combinedSchemaHash(inSchema.Hash, outSchema.Hash)
	desc := ToolDescriptor{
		Name:              def.Name,
		Version:           def.Version,
		Description:       strings.TrimSpace(def.Description),
		Kind:              KindQuery,
		Origin:            OriginLocal,
		Permission:        strings.TrimSpace(def.Permission),
		AllowedScopeKinds: scopeKinds,
		OAuthScopes:       slices.Clone(def.OAuthScopes),
		HideWithoutScope:  def.HideWithoutScope,
		ExecutionMode:     def.ExecutionMode,
		RiskLevel:         def.RiskLevel,
		AllowAutoApprove:  true,
		Exposure:          def.Exposure,
		InputSchema:       inSchema,
		OutputSchema:      outSchema,
		SchemaHash:        hash,
	}
	entry := registeredEntry{
		descriptor: desc,
		entryCheck: def.EntryCheck,
		decodeAndDigest: func(rawArgs []byte, maxBytes int64) ([]byte, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, decErr
			}
			return schema.CanonicalJSON(decoded)
		},
		invokeManaged: func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, func(context.Context) error, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, nil, decErr
			}
			var resPolicy func(context.Context) error
			if def.ResourcePolicy != nil {
				inCopy := decoded
				resPolicy = func(pCtx context.Context) error {
					return def.ResourcePolicy(pCtx, inCopy)
				}
			}
			return func(runCtx context.Context) (any, error) {
				return def.Handler(runCtx, decoded)
			}, resPolicy, nil
		},
		invokeSelf: func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, decErr
			}
			if def.ResourcePolicy != nil {
				if pErr := def.ResourcePolicy(ctx, decoded); pErr != nil {
					return nil, pErr
				}
			}
			return def.Handler(ctx, decoded)
		},
	}
	return r.add(entry)
}

// RegisterCommand validates and registers a typed CommandDef.
func RegisterCommand[In, Out any](r *Registry, def CommandDef[In, Out]) error {
	if r == nil {
		return fmt.Errorf("%w: nil registry", ErrInvalid)
	}
	if !validToolName(def.Name) || !validSemVer(def.Version) || strings.TrimSpace(def.Description) == "" ||
		strings.TrimSpace(def.Permission) == "" || !def.ExecutionMode.Valid() || !def.RiskLevel.Valid() ||
		def.Handler == nil || def.Exposure == 0 {
		return fmt.Errorf("%w: invalid command definition %q", ErrInvalid, def.Name)
	}
	if def.RiskLevel == RiskReadOnly {
		return fmt.Errorf("%w: command %q cannot use RiskReadOnly", ErrInvalid, def.Name)
	}
	scopeKinds, err := normalizeScopeKinds(def.AllowedScopeKinds)
	if err != nil {
		return err
	}
	inSchema, err := schema.Compile[In]()
	if err != nil {
		return fmt.Errorf("%w: command %q input schema: %w", ErrInvalid, def.Name, err)
	}
	outSchema, err := schema.Compile[Out]()
	if err != nil {
		return fmt.Errorf("%w: command %q output schema: %w", ErrInvalid, def.Name, err)
	}
	perm := strings.TrimSpace(def.Permission)
	idempOp := strings.TrimSpace(def.IdempotencyOp)
	hash := combinedSchemaHash(inSchema.Hash, outSchema.Hash)
	desc := ToolDescriptor{
		Name:              def.Name,
		Version:           def.Version,
		Description:       strings.TrimSpace(def.Description),
		Kind:              KindCommand,
		Origin:            OriginLocal,
		Permission:        perm,
		IdempotencyOp:     idempOp,
		AllowedScopeKinds: scopeKinds,
		OAuthScopes:       slices.Clone(def.OAuthScopes),
		HideWithoutScope:  def.HideWithoutScope,
		ExecutionMode:     def.ExecutionMode,
		RiskLevel:         def.RiskLevel,
		AllowAutoApprove:  def.AllowAutoApprove,
		Exposure:          def.Exposure,
		InputSchema:       inSchema,
		OutputSchema:      outSchema,
		SchemaHash:        hash,
	}
	entry := registeredEntry{
		descriptor: desc,
		entryCheck: def.EntryCheck,
		decodeAndDigest: func(rawArgs []byte, maxBytes int64) ([]byte, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, decErr
			}
			return schema.CanonicalJSON(decoded)
		},
		invokeManaged: func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, func(context.Context) error, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, nil, decErr
			}
			var resPolicy func(context.Context) error
			if def.ResourcePolicy != nil {
				inCopy := decoded
				resPolicy = func(pCtx context.Context) error {
					return def.ResourcePolicy(pCtx, inCopy)
				}
			}
			return func(runCtx context.Context) (any, error) {
				return def.Handler(runCtx, decoded)
			}, resPolicy, nil
		},
		invokeSelf: func(ctx context.Context, rawArgs []byte, maxBytes int64) (any, error) {
			decoded, decErr := schema.DecodeStrict[In](rawArgs, maxBytes)
			if decErr != nil {
				return nil, decErr
			}
			if def.ResourcePolicy != nil {
				if pErr := def.ResourcePolicy(ctx, decoded); pErr != nil {
					return nil, pErr
				}
			}
			return def.Handler(ctx, decoded)
		},
	}
	return r.add(entry)
}

func (r *Registry) add(e registeredEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return fmt.Errorf("%w: registry already sealed", ErrConflict)
	}
	if _, dup := r.entries[e.descriptor.Name]; dup {
		return fmt.Errorf("%w: duplicate tool name %q", ErrConflict, e.descriptor.Name)
	}
	r.entries[e.descriptor.Name] = e
	r.order = append(r.order, e.descriptor.Name)
	return nil
}

// Seal freezes the registry into an immutable Catalog after validating
// uniqueness, schema integrity, and IdempotencyOp <-> Permission authorization mappings.
func (r *Registry) Seal(opts ...SealOption) (*Catalog, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil registry", ErrInvalid)
	}
	var cfg sealOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	if r.sealed {
		return nil, fmt.Errorf("%w: registry already sealed", ErrConflict)
	}
	sortedNames := slices.Clone(r.order)
	slices.Sort(sortedNames)

	entries := make(map[string]registeredEntry, len(r.entries))
	opMapping := make(map[string]string, len(r.entries))
	h := sha256.New()
	for _, name := range sortedNames {
		e := r.entries[name]
		if e.descriptor.Kind == KindCommand && e.descriptor.IdempotencyOp != "" {
			wantPerm := e.descriptor.Permission
			if e.descriptor.IdempotencyOp != wantPerm {
				mapped, ok := cfg.idempotencyOpMapping[e.descriptor.IdempotencyOp]
				if !ok || strings.TrimSpace(mapped) != wantPerm {
					return nil, fmt.Errorf("%w: command %q idempotency_op %q must match permission %q or declare explicit mapping", ErrInvalid, name, e.descriptor.IdempotencyOp, wantPerm)
				}
				opMapping[e.descriptor.IdempotencyOp] = wantPerm
			} else {
				opMapping[e.descriptor.IdempotencyOp] = wantPerm
			}
		}
		entries[name] = e
		line, _ := json.Marshal(struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			SchemaHash string `json:"schema_hash"`
			Permission string `json:"permission"`
		}{
			Name:       e.descriptor.Name,
			Version:    e.descriptor.Version,
			SchemaHash: e.descriptor.SchemaHash,
			Permission: e.descriptor.Permission,
		})
		_, _ = h.Write(line)
	}
	r.sealed = true
	return &Catalog{
		version:   hex.EncodeToString(h.Sum(nil))[:16],
		entries:   entries,
		order:     sortedNames,
		opMapping: opMapping,
	}, nil
}

// Catalog is an immutable, concurrency-safe snapshot of sealed local tools.
type Catalog struct {
	version   string
	entries   map[string]registeredEntry
	order     []string
	opMapping map[string]string
}

// Version returns the deterministic hash representing this catalog snapshot.
func (c *Catalog) Version() string {
	if c == nil {
		return ""
	}
	return c.version
}

// Lookup returns an isolated descriptor copy for name.
func (c *Catalog) Lookup(name string) (ToolDescriptor, bool) {
	if c == nil {
		return ToolDescriptor{}, false
	}
	e, ok := c.entries[name]
	if !ok {
		return ToolDescriptor{}, false
	}
	return e.descriptor.Clone(), true
}

// List returns isolated descriptor copies in deterministic sorted name order.
func (c *Catalog) List() []ToolDescriptor {
	if c == nil {
		return nil
	}
	out := make([]ToolDescriptor, 0, len(c.order))
	for _, name := range c.order {
		out = append(out, c.entries[name].descriptor.Clone())
	}
	return out
}

// PermissionForIdempotencyOp resolves the authorized tool Permission for an
// IdempotencyOp verified at Seal time.
func (c *Catalog) PermissionForIdempotencyOp(op string) (string, bool) {
	if c == nil {
		return "", false
	}
	p, ok := c.opMapping[op]
	return p, ok
}

func combinedSchemaHash(inHash, outHash string) string {
	sum := sha256.Sum256([]byte(inHash + "|" + outHash))
	return hex.EncodeToString(sum[:])
}
