package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ScopeMode controls how an MCP server resolves the target ScopeRef per call.
type ScopeMode uint8

const (
	// ScopeModeTenantOnly binds every call to the caller's tenant scope.
	ScopeModeTenantOnly ScopeMode = iota
	// ScopeModeMultiOrg is the standard default whenever organization mode is
	// enabled: one user MCP installation seamlessly accesses 1..N organizations
	// with distinct live permissions without reinstalling or re-logging in.
	ScopeModeMultiOrg
	// ScopeModeFixedOwner locks a specialized client strictly to Extra["owner"].
	ScopeModeFixedOwner
)

// ScopeModeMultiScope is the semantic alias for ScopeModeMultiOrg when
// serving arbitrary custom scope hierarchies (for example harbor.project).
const ScopeModeMultiScope = ScopeModeMultiOrg

var (
	// ErrScopeRequired reports that an organization/enterprise-scoped tool was
	// invoked without specifying a target scope.
	ErrScopeRequired = fmt.Errorf("%w: target organization scope required; call organization discovery tool first and pass target scope", scope.ErrRequired)
	// ErrScopeHintConflict reports contradictory scope hints across sources or
	// against a fixed OAuth client owner.
	ErrScopeHintConflict = fmt.Errorf("%w: conflicting scope hints", scope.ErrHintConflict)
)

// ScopeSelector parses, reconciles, strips, and binds target ScopeRefs.
type ScopeSelector struct {
	Mode          ScopeMode
	HeaderKind    string
	HeaderID      string
	MetaKey       string
	EnvelopeField string
	DefaultKind   string
}

func (s ScopeSelector) normalized() ScopeSelector {
	if s.HeaderKind == "" {
		s.HeaderKind = "X-Scope-Kind"
	}
	if s.HeaderID == "" {
		s.HeaderID = "X-Scope-ID"
	}
	if s.MetaKey == "" {
		s.MetaKey = "pangolin/scope"
	}
	if s.Mode == ScopeModeMultiOrg && s.EnvelopeField == "" {
		s.EnvelopeField = "_pangolin_scope"
	}
	if s.DefaultKind == "" {
		s.DefaultKind = "org.organization"
	}
	return s
}

func (s ScopeSelector) extractHeaderHint(tenant string, h http.Header) (scope.ScopeRef, bool, error) {
	if h == nil {
		return scope.ScopeRef{}, false, nil
	}
	kindVals := h.Values(s.HeaderKind)
	idVals := h.Values(s.HeaderID)
	if len(kindVals) == 0 && len(idVals) == 0 {
		return scope.ScopeRef{}, false, nil
	}
	if len(kindVals) > 1 || len(idVals) > 1 {
		return scope.ScopeRef{}, false, ErrScopeHintConflict
	}
	kind := ""
	if len(kindVals) == 1 {
		kind = strings.TrimSpace(kindVals[0])
	}
	id := ""
	if len(idVals) == 1 {
		id = strings.TrimSpace(idVals[0])
	}
	if id == "" {
		return scope.ScopeRef{}, false, scope.ErrInvalid
	}
	if kind == "" {
		kind = s.DefaultKind
	}
	ref := scope.ScopeRef{TenantID: tenant, Kind: kind, ID: id}
	if err := scope.Validate(ref); err != nil {
		return scope.ScopeRef{}, false, err
	}
	return ref, true, nil
}

func (s ScopeSelector) extractMetaHint(tenant string, meta map[string]any) (scope.ScopeRef, bool, error) {
	if len(meta) == 0 {
		return scope.ScopeRef{}, false, nil
	}
	raw, ok := meta[s.MetaKey]
	if !ok || raw == nil {
		return scope.ScopeRef{}, false, nil
	}
	return s.parseHintValue(tenant, raw)
}

func (s ScopeSelector) parseHintValue(tenant string, raw any) (scope.ScopeRef, bool, error) {
	switch tv := raw.(type) {
	case string:
		id := strings.TrimSpace(tv)
		if id == "" {
			return scope.ScopeRef{}, false, scope.ErrInvalid
		}
		ref := scope.ScopeRef{TenantID: tenant, Kind: s.DefaultKind, ID: id}
		return ref, true, scope.Validate(ref)
	case map[string]any:
		kind, _ := tv["kind"].(string)
		id, _ := tv["id"].(string)
		if tVal, hasT := tv["tenant_id"].(string); hasT && strings.TrimSpace(tVal) != "" && strings.TrimSpace(tVal) != tenant {
			return scope.ScopeRef{}, false, scope.ErrDenied
		}
		kind = strings.TrimSpace(kind)
		id = strings.TrimSpace(id)
		if kind == "" {
			kind = s.DefaultKind
		}
		ref := scope.ScopeRef{TenantID: tenant, Kind: kind, ID: id}
		if err := scope.Validate(ref); err != nil {
			return scope.ScopeRef{}, false, err
		}
		return ref, true, nil
	default:
		return scope.ScopeRef{}, false, scope.ErrInvalid
	}
}

func (s ScopeSelector) extractAndStripEnvelope(tenant string, rawArgs []byte) (scope.ScopeRef, bool, []byte, error) {
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) == 0 {
		return scope.ScopeRef{}, false, []byte("{}"), nil
	}
	if s.Mode != ScopeModeMultiOrg || s.EnvelopeField == "" {
		return scope.ScopeRef{}, false, trimmed, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		// Leave invalid JSON intact so strict tool decoder reports exact error.
		return scope.ScopeRef{}, false, trimmed, nil
	}
	val, exists := obj[s.EnvelopeField]
	if !exists {
		return scope.ScopeRef{}, false, trimmed, nil
	}
	delete(obj, s.EnvelopeField)
	stripped, err := json.Marshal(obj)
	if err != nil {
		return scope.ScopeRef{}, false, nil, err
	}
	if val == nil {
		return scope.ScopeRef{}, false, stripped, nil
	}
	ref, ok, err := s.parseHintValue(tenant, val)
	if err != nil {
		return scope.ScopeRef{}, false, nil, err
	}
	return ref, ok, stripped, nil
}

// ResolveAndBind resolves candidate scope hints, rejects conflicts and fixed-owner
// escapes, strips the protocol envelope before business DTO decoding, and binds
// the target ScopeRef through scope.Registry.
func (s ScopeSelector) ResolveAndBind(
	ctx context.Context,
	reg *scope.Registry,
	desc aitools.ToolDescriptor,
	header http.Header,
	meta map[string]any,
	rawArgs []byte,
) (context.Context, []byte, error) {
	s = s.normalized()
	if ctx == nil || reg == nil {
		return nil, nil, scope.ErrDenied
	}
	_, tenant, ok := identity.Identity(ctx)
	if !ok || strings.TrimSpace(tenant) == "" {
		return nil, nil, identity.ErrUnauthenticated
	}

	hRef, hasH, err := s.extractHeaderHint(tenant, header)
	if err != nil {
		return nil, nil, err
	}
	mRef, hasM, err := s.extractMetaHint(tenant, meta)
	if err != nil {
		return nil, nil, err
	}
	eRef, hasE, strippedArgs, err := s.extractAndStripEnvelope(tenant, rawArgs)
	if err != nil {
		return nil, nil, err
	}

	var chosen scope.ScopeRef
	hasChosen := false
	for _, cand := range []struct {
		ref scope.ScopeRef
		ok  bool
	}{{hRef, hasH}, {mRef, hasM}, {eRef, hasE}} {
		if !cand.ok {
			continue
		}
		if hasChosen && cand.ref != chosen {
			return nil, nil, ErrScopeHintConflict
		}
		chosen = cand.ref
		hasChosen = true
	}

	if del, hasDel := oauthDelegationVar.Current(ctx); hasDel && del.FixedOwner != (scope.ScopeRef{}) {
		if hasChosen && chosen != del.FixedOwner {
			return nil, nil, ErrScopeHintConflict
		}
		chosen = del.FixedOwner
		hasChosen = true
	}

	tenantRef := scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
	switch s.Mode {
	case ScopeModeTenantOnly:
		if hasChosen && chosen != tenantRef {
			return nil, nil, ErrScopeHintConflict
		}
		chosen = tenantRef
	case ScopeModeFixedOwner:
		if !hasChosen {
			return nil, nil, ErrScopeRequired
		}
	case ScopeModeMultiOrg:
		if !hasChosen {
			if len(desc.AllowedScopeKinds) == 0 || slices.Contains(desc.AllowedScopeKinds, "tenant") {
				chosen = tenantRef
			} else {
				return nil, nil, ErrScopeRequired
			}
		}
	default:
		return nil, nil, scope.ErrInvalid
	}
	bound, err := reg.Bind(ctx, chosen)
	if err != nil {
		return nil, nil, err
	}
	return bound, strippedArgs, nil
}
