// Package aiworkspace provides optional template-based AI workspaces,
// reference-only MCP connection configs, coarse AI switches registered via
// platform/settings and platform/features, and batch per-tool policy resolution
// whose hard ceilings (including platform/settings.IsLocked) can never be
// overridden by mutable workspace or scope rules.
package aiworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// PermissionUse grants use of enabled workspaces in the caller's owner scope.
	PermissionUse = "aiworkspace.use"
	// PermissionManage grants creating, updating, disabling workspaces and tool policies.
	// It never grants access to another principal's conversations or plaintext secrets.
	PermissionManage = "aiworkspace.manage"
	// PermissionManageConnections grants managing reference-only MCP connections.
	PermissionManageConnections = "aiworkspace.connections.manage"
	// PermissionApprovalDecide mirrors aitools.PermissionApprovalDecide.
	PermissionApprovalDecide = aitools.PermissionApprovalDecide

	// Coarse AI switches managed via platform/settings (supports Locked Config).
	SettingAIEnabled                 = "ai.enabled"
	SettingMCPEnabled                = "ai.mcp.enabled"
	SettingDefaultAutoApproveLowRisk = "ai.tools.default_auto_approve_low_risk"

	// Ceiling feature definitions evaluated via platform/features.
	FeatureAIEnabled  = "ai.enabled"
	FeatureMCPEnabled = "ai.mcp.enabled"

	// WildcardToolName applies as a scope/workspace fallback when no exact tool rule exists.
	WildcardToolName = "*"
)

var (
	ErrInvalid                  = errors.New("AIWORKSPACE_INVALID")
	ErrNotFound                 = errors.New("AIWORKSPACE_NOT_FOUND")
	ErrConflict                 = errors.New("AIWORKSPACE_CONFLICT")
	ErrDisabled                 = errors.New("AIWORKSPACE_DISABLED")
	ErrTemplateNotFound         = errors.New("AIWORKSPACE_TEMPLATE_NOT_FOUND")
	ErrTemplateExists           = errors.New("AIWORKSPACE_TEMPLATE_EXISTS")
	ErrPolicyLocked             = errors.New("AIWORKSPACE_POLICY_LOCKED")
	ErrSecretPlaintextForbidden = errors.New("AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN")
	ErrEndpointDenied           = errors.New("AIWORKSPACE_ENDPOINT_DENIED")
)

var (
	semverPattern    = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?$`)
	secretRefPattern = regexp.MustCompile(`^(keyring|env|vault)://[A-Za-z0-9._:/-]{1,256}$`)
	cgnatPrefix      = netip.MustParsePrefix("100.64.0.0/10")
	nat64Prefix      = netip.MustParsePrefix("64:ff9b::/96")
)

// RegisterPermissions registers the four AI workspace/approval permissions into b.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "aiworkspace",
		DisplayName: "AI Workspaces",
		Description: "Use and administer scoped AI workspaces, tool policies, and MCP connections.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionUse,
		Group:       "aiworkspace",
		DisplayName: "Use AI Workspace",
		Description: "Interact with enabled AI workspaces in the current owner scope.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManage,
		Group:       "aiworkspace",
		Parent:      PermissionUse,
		DisplayName: "Manage AI Workspaces",
		Description: "Create, update, and disable workspaces and tool policies without accessing others' conversations or raw secrets.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionManageConnections,
		Group:       "aiworkspace",
		Parent:      PermissionUse,
		DisplayName: "Manage MCP Connections",
		Description: "Configure reference-only external MCP connections for workspaces in the current owner scope.",
	})
	b.Add(policy.PermissionDefinition{
		Code:        PermissionApprovalDecide,
		Group:       "aiworkspace",
		DisplayName: "Decide Tool Approvals",
		Description: "Approve, reject, or cancel pending tool execution requests in the current scope.",
	})
	return nil
}

func validateStrictBoolJSON(raw json.RawMessage) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "true" && trimmed != "false" {
		return ErrInvalid
	}
	return nil
}

// SettingDefinitions returns the coarse static AI setting definitions for platform/settings.
func SettingDefinitions() []settings.Definition {
	return []settings.Definition{
		{
			Key:               SettingAIEnabled,
			Default:           json.RawMessage(`true`),
			Inherit:           true,
			DisallowUserLayer: true,
			Validate:          validateStrictBoolJSON,
			Group:             "ai",
			DisplayName:       "AI Enabled",
			Description:       "Enables AI capabilities within the scope unless locked off by configuration.",
		},
		{
			Key:               SettingMCPEnabled,
			Default:           json.RawMessage(`true`),
			Inherit:           true,
			DisallowUserLayer: true,
			Validate:          validateStrictBoolJSON,
			Group:             "ai",
			DisplayName:       "External MCP Enabled",
			Description:       "Enables external MCP tool usage within the scope unless locked off by configuration.",
		},
		{
			Key:               SettingDefaultAutoApproveLowRisk,
			Default:           json.RawMessage(`false`),
			Inherit:           true,
			DisallowUserLayer: true,
			Validate:          validateStrictBoolJSON,
			Group:             "ai",
			DisplayName:       "Auto-Approve Low-Risk Tools",
			Description:       "Default auto-approval posture for tools whose code declares AllowAutoApprove=true.",
		},
	}
}

// FeatureDefinitions returns ceiling feature definitions for platform/features.
func FeatureDefinitions() map[string]features.Definition {
	return map[string]features.Definition{
		FeatureAIEnabled: {
			Setting:    SettingAIEnabled,
			Permission: PermissionUse,
			Kind:       features.Boolean,
			Ceiling:    true,
		},
		FeatureMCPEnabled: {
			Setting:    SettingMCPEnabled,
			Permission: PermissionUse,
			Kind:       features.Boolean,
			Ceiling:    true,
		},
	}
}

// Template is a code-declared, immutable SemVer-versioned workspace blueprint.
type Template struct {
	ID           string
	Version      string
	DisplayName  string
	Description  string
	DefaultModel string
	Instructions string
	AllowedTools []string
	Metadata     map[string]string
}

func cloneTemplate(t Template) Template {
	out := t
	out.AllowedTools = slices.Clone(t.AllowedTools)
	if len(t.Metadata) > 0 {
		out.Metadata = make(map[string]string, len(t.Metadata))
		for k, v := range t.Metadata {
			out.Metadata[k] = v
		}
	} else {
		out.Metadata = nil
	}
	return out
}

// TemplateRegistry holds immutable workspace templates indexed by (ID, Version).
type TemplateRegistry struct {
	mu      sync.RWMutex
	sealed  bool
	byKey   map[string]Template
	ordered []Template
}

// NewTemplateRegistry constructs an empty unsealed TemplateRegistry.
func NewTemplateRegistry() *TemplateRegistry {
	return &TemplateRegistry{byKey: map[string]Template{}}
}

func templateKey(id, version string) string { return id + "@" + version }

// Register adds a validated immutable template before Seal is called.
func (r *TemplateRegistry) Register(t Template) error {
	if r == nil {
		return ErrInvalid
	}
	t.ID = strings.TrimSpace(t.ID)
	t.Version = strings.TrimSpace(t.Version)
	t.DefaultModel = strings.TrimSpace(t.DefaultModel)
	if t.ID == "" || t.Version == "" || t.DefaultModel == "" || !semverPattern.MatchString(t.Version) {
		return fmt.Errorf("%w: invalid template id/version/model", ErrInvalid)
	}
	for _, tool := range t.AllowedTools {
		if strings.TrimSpace(tool) == "" {
			return fmt.Errorf("%w: empty tool name in template AllowedTools", ErrInvalid)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return fmt.Errorf("%w: template registry is sealed", ErrInvalid)
	}
	k := templateKey(t.ID, t.Version)
	if _, exists := r.byKey[k]; exists {
		return fmt.Errorf("%w: %s", ErrTemplateExists, k)
	}
	cloned := cloneTemplate(t)
	r.byKey[k] = cloned
	r.ordered = append(r.ordered, cloned)
	return nil
}

// Seal freezes the registry against further registrations.
func (r *TemplateRegistry) Seal() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.sealed = true
	r.mu.Unlock()
}

// Get returns a cloned template matching id and exact version.
func (r *TemplateRegistry) Get(id, version string) (Template, bool) {
	if r == nil {
		return Template{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.byKey[templateKey(strings.TrimSpace(id), strings.TrimSpace(version))]
	if !ok {
		return Template{}, false
	}
	return cloneTemplate(t), true
}

// Latest returns the most recently registered template for id.
func (r *TemplateRegistry) Latest(id string) (Template, bool) {
	if r == nil {
		return Template{}, false
	}
	id = strings.TrimSpace(id)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i := len(r.ordered) - 1; i >= 0; i-- {
		if r.ordered[i].ID == id {
			return cloneTemplate(r.ordered[i]), true
		}
	}
	return Template{}, false
}

// List returns cloned snapshots of all registered templates.
func (r *TemplateRegistry) List() []Template {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Template, len(r.ordered))
	for i, t := range r.ordered {
		out[i] = cloneTemplate(t)
	}
	return out
}

// Workspace is a scoped workspace instance derived from a pinned Template version.
type Workspace struct {
	ID              string
	Owner           scope.ScopeRef
	TemplateID      string
	TemplateVersion string
	Name            string
	Model           string
	Instructions    string
	Enabled         bool
	Revision        int64
	CreatedBy       scope.PrincipalRef
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DisabledAt      *time.Time
	DisabledBy      *scope.PrincipalRef
}

func cloneWorkspace(ws Workspace) Workspace {
	out := ws
	if ws.DisabledAt != nil {
		t := *ws.DisabledAt
		out.DisabledAt = &t
	}
	if ws.DisabledBy != nil {
		p := *ws.DisabledBy
		out.DisabledBy = &p
	}
	return out
}

// ToolPolicyRecord stores optional per-field overrides for one tool at one
// scope layer (zero Scope means Global) and optional WorkspaceID.
type ToolPolicyRecord struct {
	Scope            scope.ScopeRef
	WorkspaceID      string
	ToolName         string
	Enabled          *bool
	RequiresApproval *bool
	Revision         int64
	UpdatedAt        time.Time
}

func cloneToolPolicyRecord(r ToolPolicyRecord) ToolPolicyRecord {
	out := r
	if r.Enabled != nil {
		v := *r.Enabled
		out.Enabled = &v
	}
	if r.RequiresApproval != nil {
		v := *r.RequiresApproval
		out.RequiresApproval = &v
	}
	return out
}

// MCPConnection stores a scoped external MCP connection configuration using
// secret references only (never plaintext secrets).
type MCPConnection struct {
	ID          string
	Owner       scope.ScopeRef
	WorkspaceID string
	Name        string
	Transport   string // "http" or "stdio"
	EndpointURL string
	Command     string
	Args        []string
	SecretRef   string
	Enabled     bool
	Revision    int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func cloneMCPConnection(c MCPConnection) MCPConnection {
	out := c
	out.Args = slices.Clone(c.Args)
	return out
}

// ValidateSecretRef ensures secret references never contain plaintext tokens or credentials.
func ValidateSecretRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	lower := strings.ToLower(ref)
	if strings.Contains(ref, " ") ||
		strings.Contains(lower, "bearer") ||
		strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "ghp_") ||
		strings.HasPrefix(lower, "xox") ||
		strings.Contains(ref, "@") {
		return fmt.Errorf("%w: inline credential material is forbidden", ErrSecretPlaintextForbidden)
	}
	if !secretRefPattern.MatchString(ref) {
		return fmt.Errorf("%w: expected keyring://, env://, or vault:// reference", ErrSecretPlaintextForbidden)
	}
	return nil
}

// ValidateConnection checks transport, SSRF safety, command safety, and secret references.
func ValidateConnection(c MCPConnection, allowInsecureLoopback bool) error {
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("%w: connection id and name required", ErrInvalid)
	}
	if scope.Validate(c.Owner) != nil {
		return fmt.Errorf("%w: invalid owner scope", ErrInvalid)
	}
	if err := ValidateSecretRef(c.SecretRef); err != nil {
		return err
	}
	switch c.Transport {
	case "http":
		if strings.TrimSpace(c.Command) != "" || len(c.Args) > 0 {
			return fmt.Errorf("%w: http transport must not declare stdio command/args", ErrInvalid)
		}
		return validateHTTPEndpoint(c.EndpointURL, allowInsecureLoopback)
	case "stdio":
		if strings.TrimSpace(c.EndpointURL) != "" {
			return fmt.Errorf("%w: stdio transport must not declare endpoint URL", ErrInvalid)
		}
		if strings.TrimSpace(c.Command) == "" {
			return fmt.Errorf("%w: stdio command required", ErrInvalid)
		}
		if strings.ContainsAny(c.Command, ";|&$`\r\n") {
			return fmt.Errorf("%w: shell metacharacters forbidden in stdio command", ErrInvalid)
		}
		for _, a := range c.Args {
			if strings.ContainsAny(a, "\r\n") {
				return fmt.Errorf("%w: newline forbidden in stdio arg", ErrInvalid)
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported transport %q", ErrInvalid, c.Transport)
	}
}

func validateHTTPEndpoint(raw string, allowInsecureLoopback bool) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid endpoint URL", ErrEndpointDenied)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo credentials in endpoint URL forbidden", ErrSecretPlaintextForbidden)
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing endpoint host", ErrEndpointDenied)
	}
	if scheme == "http" {
		if !allowInsecureLoopback || !isLoopbackHost(host) {
			return fmt.Errorf("%w: plaintext http endpoint forbidden", ErrEndpointDenied)
		}
		return nil
	}
	if scheme != "https" {
		return fmt.Errorf("%w: endpoint scheme must be https", ErrEndpointDenied)
	}
	if ip := net.ParseIP(host); ip != nil {
		if addr, ok := netip.AddrFromSlice(ip); ok && isBlockedAddr(addr.Unmap()) {
			if !(allowInsecureLoopback && addr.Unmap().IsLoopback()) {
				return fmt.Errorf("%w: blocked non-public IP literal", ErrEndpointDenied)
			}
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

func isBlockedAddr(addr netip.Addr) bool {
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) ||
		nat64Prefix.Contains(addr)
}
