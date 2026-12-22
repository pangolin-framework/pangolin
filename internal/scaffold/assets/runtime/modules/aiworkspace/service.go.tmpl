package aiworkspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ServiceConfig wires Service dependencies.
type ServiceConfig struct {
	Store                 Store
	Templates             *TemplateRegistry
	Catalog               *aitools.Catalog
	Authorizer            policy.Authorizer
	Settings              SettingsResolver
	Clock                 clock.Clock
	AllowInsecureLoopback bool
}

// Service manages scoped Workspaces, per-tool policy overrides, and
// reference-only MCP connections with strict permission and CAS enforcement.
type Service struct {
	cfg ServiceConfig
}

// NewService validates cfg and returns a Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil || cfg.Templates == nil || cfg.Authorizer == nil {
		return nil, ErrInvalid
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Service{cfg: cfg}, nil
}

// CreateWorkspaceInput specifies parameters for creating a Workspace from a template.
type CreateWorkspaceInput struct {
	ID              string
	TemplateID      string
	TemplateVersion string
	Name            string
	Model           string
	Instructions    string
}

// CreateWorkspace creates a new Workspace pinned to an exact Template version.
func (s *Service) CreateWorkspace(ctx context.Context, in CreateWorkspaceInput) (Workspace, error) {
	b, err := s.require(ctx, PermissionManage)
	if err != nil {
		return Workspace{}, err
	}
	in.ID = strings.TrimSpace(in.ID)
	in.TemplateID = strings.TrimSpace(in.TemplateID)
	in.TemplateVersion = strings.TrimSpace(in.TemplateVersion)
	in.Name = strings.TrimSpace(in.Name)
	if in.ID == "" || in.TemplateID == "" || in.Name == "" {
		return Workspace{}, ErrInvalid
	}
	var (
		tpl Template
		ok  bool
	)
	if in.TemplateVersion == "" {
		tpl, ok = s.cfg.Templates.Latest(in.TemplateID)
	} else {
		tpl, ok = s.cfg.Templates.Get(in.TemplateID, in.TemplateVersion)
	}
	if !ok {
		return Workspace{}, ErrTemplateNotFound
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = tpl.DefaultModel
	}
	instructions := in.Instructions
	if strings.TrimSpace(instructions) == "" {
		instructions = tpl.Instructions
	}
	now := s.cfg.Clock.Now().UTC()
	ws := Workspace{
		ID:              in.ID,
		Owner:           b.Ref,
		TemplateID:      tpl.ID,
		TemplateVersion: tpl.Version,
		Name:            in.Name,
		Model:           model,
		Instructions:    instructions,
		Enabled:         true,
		Revision:        1,
		CreatedBy:       b.Principal,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.cfg.Store.CreateWorkspace(ctx, ws); err != nil {
		return Workspace{}, err
	}
	return ws, nil
}

// GetWorkspace retrieves a workspace in the caller's owner scope.
func (s *Service) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	b, err := s.require(ctx, PermissionUse)
	if err != nil {
		return Workspace{}, err
	}
	return s.cfg.Store.GetWorkspace(ctx, b.Ref, id)
}

// ListWorkspaces lists workspaces strictly within the caller's owner scope.
func (s *Service) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	b, err := s.require(ctx, PermissionUse)
	if err != nil {
		return nil, err
	}
	return s.cfg.Store.ListWorkspaces(ctx, b.Ref)
}

// UpdateWorkspaceInput updates mutable fields of a workspace with CAS revision fencing.
type UpdateWorkspaceInput struct {
	ID               string
	ExpectedRevision int64
	Name             string
	Model            string
	Instructions     string
}

// UpdateWorkspace updates workspace settings without altering its pinned TemplateVersion.
func (s *Service) UpdateWorkspace(ctx context.Context, in UpdateWorkspaceInput) (Workspace, error) {
	b, err := s.require(ctx, PermissionManage)
	if err != nil {
		return Workspace{}, err
	}
	if in.ID == "" || in.ExpectedRevision <= 0 || strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Model) == "" {
		return Workspace{}, ErrInvalid
	}
	cur, err := s.cfg.Store.GetWorkspace(ctx, b.Ref, in.ID)
	if err != nil {
		return Workspace{}, err
	}
	cur.Name = strings.TrimSpace(in.Name)
	cur.Model = strings.TrimSpace(in.Model)
	cur.Instructions = in.Instructions
	cur.UpdatedAt = s.cfg.Clock.Now().UTC()
	return s.cfg.Store.UpdateWorkspace(ctx, cur, in.ExpectedRevision)
}

// DisableWorkspace disables a workspace immediately so subsequent requests and
// in-flight Run resumes fail with ErrDisabled.
func (s *Service) DisableWorkspace(ctx context.Context, id string, expectedRevision int64) (Workspace, error) {
	b, err := s.require(ctx, PermissionManage)
	if err != nil {
		return Workspace{}, err
	}
	cur, err := s.cfg.Store.GetWorkspace(ctx, b.Ref, id)
	if err != nil {
		return Workspace{}, err
	}
	now := s.cfg.Clock.Now().UTC()
	actor := b.Principal
	cur.Enabled = false
	cur.DisabledAt = &now
	cur.DisabledBy = &actor
	cur.UpdatedAt = now
	return s.cfg.Store.UpdateWorkspace(ctx, cur, expectedRevision)
}

// SetToolPolicy writes a per-field tool override while rejecting attempts to
// relax hard code ceilings (AllowAutoApprove==false or OriginExternal) or
// locked platform/settings keys.
func (s *Service) SetToolPolicy(ctx context.Context, rec ToolPolicyRecord, expectedRevision int64) (ToolPolicyRecord, error) {
	b, err := s.require(ctx, PermissionManage)
	if err != nil {
		return ToolPolicyRecord{}, err
	}
	if strings.TrimSpace(rec.ToolName) == "" {
		return ToolPolicyRecord{}, ErrInvalid
	}
	if rec.Scope != (scope.ScopeRef{}) && rec.Scope != b.Ref {
		return ToolPolicyRecord{}, scope.ErrDenied
	}
	rec.Scope = b.Ref
	if rec.WorkspaceID != "" {
		if _, err := s.cfg.Store.GetWorkspace(ctx, b.Ref, rec.WorkspaceID); err != nil {
			return ToolPolicyRecord{}, err
		}
	}
	if rec.RequiresApproval != nil && !*rec.RequiresApproval {
		if s.cfg.Settings != nil && s.cfg.Settings.IsLocked(SettingDefaultAutoApproveLowRisk) {
			if val, _, sErr := resolveBoolSetting(ctx, s.cfg.Settings, SettingDefaultAutoApproveLowRisk); sErr != nil {
				return ToolPolicyRecord{}, sErr
			} else if !val {
				return ToolPolicyRecord{}, fmt.Errorf("%w: %s is locked false", ErrPolicyLocked, SettingDefaultAutoApproveLowRisk)
			}
		}
		if s.cfg.Catalog != nil && rec.ToolName != WildcardToolName {
			if desc, ok := s.cfg.Catalog.Lookup(rec.ToolName); ok {
				if desc.Origin == aitools.OriginExternal || (desc.Kind == aitools.KindCommand && !desc.AllowAutoApprove) {
					return ToolPolicyRecord{}, fmt.Errorf("%w: tool %q forbids disabling approval", ErrPolicyLocked, rec.ToolName)
				}
			}
		}
	}
	if rec.Enabled != nil && *rec.Enabled && s.cfg.Settings != nil && s.cfg.Settings.IsLocked(SettingAIEnabled) {
		if val, _, sErr := resolveBoolSetting(ctx, s.cfg.Settings, SettingAIEnabled); sErr != nil {
			return ToolPolicyRecord{}, sErr
		} else if !val {
			return ToolPolicyRecord{}, fmt.Errorf("%w: %s is locked false", ErrPolicyLocked, SettingAIEnabled)
		}
	}
	rec.UpdatedAt = s.cfg.Clock.Now().UTC()
	return s.cfg.Store.PutToolPolicy(ctx, rec, expectedRevision)
}

// ClearToolPolicy removes an explicit override so parent/default inheritance resumes.
func (s *Service) ClearToolPolicy(ctx context.Context, workspaceID, toolName string) error {
	b, err := s.require(ctx, PermissionManage)
	if err != nil {
		return err
	}
	return s.cfg.Store.DeleteToolPolicy(ctx, b.Ref, workspaceID, toolName)
}

// CreateMCPConnection validates and stores a reference-only external MCP connection.
func (s *Service) CreateMCPConnection(ctx context.Context, conn MCPConnection) (MCPConnection, error) {
	b, err := s.require(ctx, PermissionManageConnections)
	if err != nil {
		return MCPConnection{}, err
	}
	conn.Owner = b.Ref
	if err := ValidateConnection(conn, s.cfg.AllowInsecureLoopback); err != nil {
		return MCPConnection{}, err
	}
	if conn.WorkspaceID != "" {
		if _, err := s.cfg.Store.GetWorkspace(ctx, b.Ref, conn.WorkspaceID); err != nil {
			return MCPConnection{}, err
		}
	}
	now := s.cfg.Clock.Now().UTC()
	conn.Revision = 1
	conn.CreatedAt = now
	conn.UpdatedAt = now
	if err := s.cfg.Store.CreateMCPConnection(ctx, conn); err != nil {
		return MCPConnection{}, err
	}
	return conn, nil
}

// GetMCPConnection retrieves one reference-only MCP connection in the caller's scope.
func (s *Service) GetMCPConnection(ctx context.Context, id string) (MCPConnection, error) {
	b, err := s.require(ctx, PermissionManageConnections)
	if err != nil {
		return MCPConnection{}, err
	}
	return s.cfg.Store.GetMCPConnection(ctx, b.Ref, id)
}

// ListMCPConnections lists reference-only MCP connections in the caller's scope.
func (s *Service) ListMCPConnections(ctx context.Context, workspaceID string) ([]MCPConnection, error) {
	b, err := s.require(ctx, PermissionManageConnections)
	if err != nil {
		return nil, err
	}
	return s.cfg.Store.ListMCPConnections(ctx, b.Ref, workspaceID)
}

// UpdateMCPConnection updates a connection with strict secret-ref, SSRF, and CAS checks.
func (s *Service) UpdateMCPConnection(ctx context.Context, conn MCPConnection, expectedRevision int64) (MCPConnection, error) {
	b, err := s.require(ctx, PermissionManageConnections)
	if err != nil {
		return MCPConnection{}, err
	}
	conn.Owner = b.Ref
	if err := ValidateConnection(conn, s.cfg.AllowInsecureLoopback); err != nil {
		return MCPConnection{}, err
	}
	conn.UpdatedAt = s.cfg.Clock.Now().UTC()
	return s.cfg.Store.UpdateMCPConnection(ctx, conn, expectedRevision)
}

// DeleteMCPConnection removes a connection in the caller's owner scope.
func (s *Service) DeleteMCPConnection(ctx context.Context, id string) error {
	b, err := s.require(ctx, PermissionManageConnections)
	if err != nil {
		return err
	}
	return s.cfg.Store.DeleteMCPConnection(ctx, b.Ref, id)
}

func (s *Service) require(ctx context.Context, perm string) (scope.ScopeBinding, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if err := policy.Require(ctx, s.cfg.Authorizer, perm, nil); err != nil {
		return scope.ScopeBinding{}, err
	}
	return b, nil
}
