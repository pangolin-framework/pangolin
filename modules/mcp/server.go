package mcp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ServerConfig wires a panGOlin-governed MCP Server.
type ServerConfig struct {
	Name          string
	Version       string
	Catalog       *aitools.Catalog
	Executor      *aitools.Executor
	Registry      *scope.Registry
	Bridge        *TokenBridge
	Selector      ScopeSelector
	PolicyStore   aitools.ToolPolicyStore
	Authorizer    policy.Authorizer
	CursorKey     []byte
	Clock         clock.Clock
	PageSize      int
	StdioIdentity func(context.Context) (context.Context, error)
	Logger        *slog.Logger
}

// Server hosts a single panGOlin MCP endpoint backed by go-sdk v1.9.1 with
// live per-call authorization, multi-org scope resolution, HMAC-bound cursors,
// SSE write-deadline clearance, and stdio stderr logging isolation.
type Server struct {
	cfg       ServerConfig
	cursorKey []byte
	selector  ScopeSelector
	clock     clock.Clock
	logger    *slog.Logger
	inner     *sdkmcp.Server
}

// NewServer validates cfg and constructs an MCP Server.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Catalog == nil || cfg.Executor == nil || cfg.Registry == nil || cfg.Bridge == nil {
		return nil, aitools.ErrInvalid
	}
	if strings.TrimSpace(cfg.Name) == "" {
		cfg.Name = "pangolin-mcp"
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "1.0.0"
	}
	if cfg.PageSize <= 0 {
		cfg.PageSize = 50
	}
	key := slices.Clone(cfg.CursorKey)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	s := &Server{
		cfg:       cfg,
		cursorKey: key,
		selector:  cfg.Selector.normalized(),
		clock:     clock.Effective(cfg.Clock),
		logger:    logger,
	}
	inner := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    cfg.Name,
		Version: cfg.Version,
	}, &sdkmcp.ServerOptions{
		Logger: logger,
		Capabilities: &sdkmcp.ServerCapabilities{
			Tools: &sdkmcp.ToolCapabilities{},
		},
	})
	inner.AddReceivingMiddleware(s.middleware)
	s.inner = inner
	return s, nil
}

// Inner exposes the underlying SDK *mcp.Server (for tests or InMemoryTransport).
func (s *Server) Inner() *sdkmcp.Server { return s.inner }

// StreamableHTTPHandler returns an http.Handler serving Streamable HTTP while
// clearing the per-response write deadline via http.ResponseController so host
// WriteTimeout limits (e.g. 6s scaffold default) do not sever SSE streams.
func (s *Server) StreamableHTTPHandler(opts *sdkmcp.StreamableHTTPOptions) http.Handler {
	cfg := sdkmcp.StreamableHTTPOptions{Stateless: true}
	if opts != nil {
		cfg = *opts
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return s.inner
	}, &cfg)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		handler.ServeHTTP(w, r)
	})
}

// ServeStdio serves MCP over a stdio transport with all diagnostics pinned to stderr.
func (s *Server) ServeStdio(ctx context.Context, transport sdkmcp.Transport) error {
	if transport == nil {
		transport = &sdkmcp.StdioTransport{}
	}
	return s.inner.Run(ctx, transport)
}

func (s *Server) middleware(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
	return func(ctx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
		switch method {
		case "tools/list":
			return s.handleListTools(ctx, req)
		case "tools/call":
			return s.handleCallTool(ctx, req)
		default:
			return next(ctx, method, req)
		}
	}
}

func (s *Server) authenticate(ctx context.Context, req sdkmcp.Request) (context.Context, error) {
	extra := req.GetExtra()
	if extra != nil && extra.TokenInfo != nil {
		return s.cfg.Bridge.Install(ctx, extra.TokenInfo)
	}
	if s.cfg.StdioIdentity != nil {
		return s.cfg.StdioIdentity(ctx)
	}
	return nil, identity.ErrUnauthenticated
}

type cursorPayload struct {
	Principal      scope.PrincipalRef `json:"p"`
	Tenant         string             `json:"t"`
	Scope          scope.ScopeRef     `json:"s"`
	CatalogVersion string             `json:"cv"`
	PolicyVersion  string             `json:"pv"`
	Offset         int                `json:"o"`
	IssuedAtUnix   int64              `json:"iat"`
}

func (s *Server) encodeCursor(p cursorPayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.cursorKey)
	_, _ = mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Server) decodeCursor(token string, expectedPrincipal scope.PrincipalRef, expectedTenant string, expectedScope scope.ScopeRef, catalogVer, policyVer string) (int, error) {
	if token == "" {
		return 0, nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return 0, errors.New("INVALID_CURSOR")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(raw) > 4096 {
		return 0, errors.New("INVALID_CURSOR")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, errors.New("INVALID_CURSOR")
	}
	mac := hmac.New(sha256.New, s.cursorKey)
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return 0, errors.New("INVALID_CURSOR")
	}
	var p cursorPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return 0, errors.New("INVALID_CURSOR")
	}
	if p.Principal != expectedPrincipal || p.Tenant != expectedTenant || p.Scope != expectedScope ||
		p.CatalogVersion != catalogVer || p.PolicyVersion != policyVer || p.Offset < 0 {
		return 0, errors.New("INVALID_CURSOR")
	}
	if s.clock.Now().UTC().Unix()-p.IssuedAtUnix > 3600 {
		return 0, errors.New("CURSOR_EXPIRED")
	}
	return p.Offset, nil
}

func (s *Server) handleListTools(ctx context.Context, req sdkmcp.Request) (*sdkmcp.ListToolsResult, error) {
	authed, err := s.authenticate(ctx, req)
	if err != nil {
		return nil, errors.New("UNAUTHENTICATED")
	}
	principal, tenant, ok := identity.Identity(authed)
	if !ok {
		return nil, errors.New("UNAUTHENTICATED")
	}
	var params *sdkmcp.ListToolsParams
	if req.GetParams() != nil {
		params, _ = req.GetParams().(*sdkmcp.ListToolsParams)
	}
	var header http.Header
	var meta map[string]any
	cursor := ""
	if req.GetExtra() != nil {
		header = req.GetExtra().Header
	}
	if params != nil {
		meta = params.Meta
		cursor = params.Cursor
	}

	// Check whether a single fixed scope is already bound via FixedOwner, header, or _meta.
	boundCtx := authed
	boundScope := scope.ScopeRef{}
	prebound := false
	if del, hasDel := oauthDelegationVar.Current(authed); hasDel && del.FixedOwner != (scope.ScopeRef{}) {
		boundScope = del.FixedOwner
		prebound = true
	}
	if hRef, hasH, hErr := s.selector.extractHeaderHint(tenant, header); hErr != nil {
		return nil, errors.New("SCOPE_HINT_CONFLICT")
	} else if hasH {
		if prebound && hRef != boundScope {
			return nil, errors.New("SCOPE_HINT_CONFLICT")
		}
		boundScope = hRef
		prebound = true
	}
	if mRef, hasM, mErr := s.selector.extractMetaHint(tenant, meta); mErr != nil {
		return nil, errors.New("SCOPE_HINT_CONFLICT")
	} else if hasM {
		if prebound && mRef != boundScope {
			return nil, errors.New("SCOPE_HINT_CONFLICT")
		}
		boundScope = mRef
		prebound = true
	}
	if s.selector.Mode == ScopeModeTenantOnly {
		boundScope = scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
		prebound = true
	}
	if prebound {
		boundCtx, err = s.cfg.Registry.Bind(authed, boundScope)
		if err != nil {
			return nil, errors.New("PERMISSION_DENIED")
		}
	}

	all := s.cfg.Catalog.List()
	names := make([]string, 0, len(all))
	for _, d := range all {
		names = append(names, d.Name)
	}
	policyVer := "static"
	var overrides map[string]aitools.ToolPolicyOverride
	if prebound && s.cfg.PolicyStore != nil {
		overrides, policyVer, err = s.cfg.PolicyStore.ResolveBatch(boundCtx, boundScope, "", names)
		if err != nil {
			return nil, errors.New("POLICY_UNAVAILABLE")
		}
	}

	filtered := make([]*sdkmcp.Tool, 0, len(all))
	for _, d := range all {
		if !d.Exposure.Allows(aitools.ExposeMCP) {
			continue
		}
		if d.Origin == aitools.OriginExternal {
			// External tools must never be auto-re-exported on the local MCP server.
			continue
		}
		if prebound {
			if len(d.AllowedScopeKinds) > 0 && !slices.Contains(d.AllowedScopeKinds, boundScope.Kind) {
				continue
			}
			if s.cfg.Authorizer != nil {
				if aErr := policy.Require(boundCtx, s.cfg.Authorizer, d.Permission, nil); aErr != nil {
					continue
				}
			}
			if overrides != nil {
				eff := aitools.ResolveEffectivePolicy(d, overrides[d.Name], policyVer)
				if !eff.Enabled {
					continue
				}
			}
		} else {
			// ScopeModeMultiOrg before selecting a specific org: expose static
			// system tools (unless HideWithoutScope is true) without leaking
			// org-private workspace overrides, dynamic external tools, or data.
			if d.HideWithoutScope {
				continue
			}
		}

		inSchema := cloneSchemaMap(d.InputSchema.MCP)
		if s.selector.Mode == ScopeModeMultiOrg && !prebound && needsOrgScope(d) && s.selector.EnvelopeField != "" {
			injectEnvelopeSchema(inSchema, s.selector.EnvelopeField)
		}
		var outSchema any
		if len(d.OutputSchema.MCP) > 0 {
			outSchema = cloneSchemaMap(d.OutputSchema.MCP)
		}
		filtered = append(filtered, &sdkmcp.Tool{
			Name:         d.Name,
			Description:  d.Description,
			InputSchema:  inSchema,
			OutputSchema: outSchema,
		})
	}

	offset, err := s.decodeCursor(cursor, principal, tenant, boundScope, s.cfg.Catalog.Version(), policyVer)
	if err != nil {
		return nil, err
	}
	if offset > len(filtered) {
		return nil, errors.New("INVALID_CURSOR")
	}
	end := offset + s.cfg.PageSize
	nextCursor := ""
	if end < len(filtered) {
		nextCursor, err = s.encodeCursor(cursorPayload{
			Principal:      principal,
			Tenant:         tenant,
			Scope:          boundScope,
			CatalogVersion: s.cfg.Catalog.Version(),
			PolicyVersion:  policyVer,
			Offset:         end,
			IssuedAtUnix:   s.clock.Now().UTC().Unix(),
		})
		if err != nil {
			return nil, errors.New("INTERNAL")
		}
	} else {
		end = len(filtered)
	}
	return &sdkmcp.ListToolsResult{
		Tools:      filtered[offset:end],
		NextCursor: nextCursor,
	}, nil
}

func (s *Server) handleCallTool(ctx context.Context, req sdkmcp.Request) (*sdkmcp.CallToolResult, error) {
	authed, err := s.authenticate(ctx, req)
	if err != nil {
		return nil, errors.New("UNAUTHENTICATED")
	}
	params, ok := req.GetParams().(*sdkmcp.CallToolParamsRaw)
	if !ok || params == nil || strings.TrimSpace(params.Name) == "" {
		return nil, errors.New("INVALID_PARAMS")
	}
	desc, found := s.cfg.Catalog.Lookup(params.Name)
	if !found || !desc.Exposure.Allows(aitools.ExposeMCP) || desc.Origin == aitools.OriginExternal {
		return errorToolResult("TOOL_NOT_FOUND", "tool not available"), nil
	}
	var header http.Header
	if req.GetExtra() != nil {
		header = req.GetExtra().Header
	}
	boundCtx, strippedArgs, err := s.selector.ResolveAndBind(authed, s.cfg.Registry, desc, header, params.Meta, params.Arguments)
	if err != nil {
		return mapCallError(err), nil
	}

	var authSrc aitools.AuthSourceRef
	if del, hasDel := oauthDelegationVar.Current(authed); hasDel {
		authSrc = aitools.AuthSourceRef{
			Method:   MethodOIDCMCP,
			ClientID: del.ClientID,
			GrantID:  del.GrantID,
		}
	}
	idemKey := ""
	if params.Meta != nil {
		if k, ok := params.Meta["pangolin/idempotency_key"].(string); ok {
			idemKey = strings.TrimSpace(k)
		}
	}
	res, err := s.cfg.Executor.Execute(boundCtx, aitools.CallRequest{
		ToolName:       desc.Name,
		Args:           strippedArgs,
		Surface:        aitools.ExposeMCP,
		IdempotencyKey: idemKey,
		AuthSource:     authSrc,
	})
	if err != nil {
		return mapCallError(err), nil
	}

	var structured any
	dec := json.NewDecoder(bytes.NewReader(res.Output))
	dec.UseNumber()
	if err := dec.Decode(&structured); err != nil {
		return errorToolResult("INTERNAL", "invalid tool output"), nil
	}
	return &sdkmcp.CallToolResult{
		Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: string(res.Output)}},
		StructuredContent: structured,
	}, nil
}

func mapCallError(err error) *sdkmcp.CallToolResult {
	var apr *aitools.ApprovalRequiredError
	if errors.As(err, &apr) {
		payload := map[string]any{
			"code":        "APPROVAL_REQUIRED",
			"message":     "tool execution paused pending human approval; not executed yet",
			"approval_id": apr.ApprovalID,
		}
		raw, _ := json.Marshal(payload)
		return &sdkmcp.CallToolResult{
			IsError:           true,
			Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}},
			StructuredContent: payload,
		}
	}
	code, msg := "TOOL_ERROR", "tool execution failed"
	switch {
	case errors.Is(err, scope.ErrRequired):
		code, msg = "SCOPE_REQUIRED", "target organization scope required; call organization discovery tool first"
	case errors.Is(err, scope.ErrHintConflict):
		code, msg = "SCOPE_HINT_CONFLICT", "conflicting scope hints"
	case errors.Is(err, scope.ErrDenied):
		code, msg = "PERMISSION_DENIED", "permission denied for target scope"
	case errors.Is(err, scope.ErrKindUnsupported):
		code, msg = "SCOPE_KIND_UNSUPPORTED", "scope kind not supported for this tool"
	case errors.Is(err, aitools.ErrPolicyDenied):
		code, msg = "POLICY_DENIED", "tool disabled by policy"
	case errors.Is(err, aitools.ErrApprovalInvalidated):
		code, msg = "APPROVAL_INVALIDATED", "approval is no longer valid"
	case errors.Is(err, aitools.ErrApprovalExpired):
		code, msg = "APPROVAL_EXPIRED", "approval has expired"
	case errors.Is(err, aitools.ErrApprovalClaimConflict):
		code, msg = "APPROVAL_CONFLICT", "approval already claimed or superseded"
	case errors.Is(err, identity.ErrUnauthenticated):
		code, msg = "UNAUTHENTICATED", "authentication required"
	}
	return errorToolResult(code, msg)
}

func errorToolResult(code, message string) *sdkmcp.CallToolResult {
	payload := map[string]any{"code": code, "message": message}
	raw, _ := json.Marshal(payload)
	return &sdkmcp.CallToolResult{
		IsError:           true,
		Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}},
		StructuredContent: payload,
	}
}

func needsOrgScope(d aitools.ToolDescriptor) bool {
	return len(d.AllowedScopeKinds) > 0 && !slices.Contains(d.AllowedScopeKinds, "tenant")
}

func injectEnvelopeSchema(schema map[string]any, field string) {
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		props = map[string]any{}
		schema["properties"] = props
	}
	if _, exists := props[field]; exists {
		return
	}
	props[field] = map[string]any{
		"type":        "object",
		"description": "Target organization or enterprise scope (stripped before business execution).",
		"properties": map[string]any{
			"kind": map[string]any{"type": "string", "description": "Scope kind (defaults to org.organization)."},
			"id":   map[string]any{"type": "string", "description": "Exact target scope ID."},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	}
}

func cloneSchemaMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{"type": "object"}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return maps.Clone(in)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return maps.Clone(in)
	}
	return out
}

// CapabilityQueryInput is the empty input DTO for the optional per-organization
// capability inspection helper tool.
type CapabilityQueryInput struct{}

// CapabilityItem summarizes one tool's effective status for the caller in the bound scope.
type CapabilityItem struct {
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	RequiresApproval bool   `json:"requires_approval"`
}

// CapabilityQueryOutput lists the caller's effective tools in the bound organization.
type CapabilityQueryOutput struct {
	ScopeKind string           `json:"scope_kind"`
	ScopeID   string           `json:"scope_id"`
	Tools     []CapabilityItem `json:"tools"`
}

// NewCapabilityDiscoveryDef builds an optional host-registered QueryDef that lets
// a single multi-org MCP connection inspect the caller's effective enabled tools
// and approval posture inside the currently bound organization.
func NewCapabilityDiscoveryDef(catalog *aitools.Catalog, authorizer policy.Authorizer, policyStore aitools.ToolPolicyStore, allowedScopeKinds []string) aitools.QueryDef[CapabilityQueryInput, CapabilityQueryOutput] {
	return aitools.QueryDef[CapabilityQueryInput, CapabilityQueryOutput]{
		Name:              "mcp.capabilities",
		Version:           "1.0.0",
		Description:       "Inspect effective MCP tools and approval requirements for the bound scope.",
		Permission:        "mcp.capabilities.read",
		AllowedScopeKinds: slices.Clone(allowedScopeKinds),
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskReadOnly,
		Exposure:          aitools.ExposeMCP,
		Handler: func(ctx context.Context, _ CapabilityQueryInput) (CapabilityQueryOutput, error) {
			b, ok := scope.Current(ctx)
			if !ok {
				return CapabilityQueryOutput{}, scope.ErrDenied
			}
			all := catalog.List()
			names := make([]string, 0, len(all))
			for _, d := range all {
				names = append(names, d.Name)
			}
			var overrides map[string]aitools.ToolPolicyOverride
			policyVer := "default"
			if policyStore != nil {
				var err error
				overrides, policyVer, err = policyStore.ResolveBatch(ctx, b.Ref, "", names)
				if err != nil {
					return CapabilityQueryOutput{}, err
				}
			}
			items := make([]CapabilityItem, 0, len(all))
			for _, d := range all {
				if !d.Exposure.Allows(aitools.ExposeMCP) || d.Origin == aitools.OriginExternal {
					continue
				}
				if len(d.AllowedScopeKinds) > 0 && !slices.Contains(d.AllowedScopeKinds, b.Ref.Kind) {
					continue
				}
				if authorizer != nil && policy.Require(ctx, authorizer, d.Permission, nil) != nil {
					continue
				}
				ov := aitools.ToolPolicyOverride{}
				if overrides != nil {
					ov = overrides[d.Name]
				}
				eff := aitools.ResolveEffectivePolicy(d, ov, policyVer)
				if !eff.Enabled {
					continue
				}
				items = append(items, CapabilityItem{
					Name:             d.Name,
					Kind:             d.Kind.String(),
					RequiresApproval: eff.RequiresApproval,
				})
			}
			return CapabilityQueryOutput{
				ScopeKind: b.Ref.Kind,
				ScopeID:   b.Ref.ID,
				Tools:     items,
			}, nil
		},
	}
}
