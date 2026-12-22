package aiworkspace

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// Store is the neutral persistence port for workspaces, batch tool policies,
// and reference-only MCP connections. Durable three-database implementations
// live in modules/aiworkspace/database.
type Store interface {
	CreateWorkspace(ctx context.Context, ws Workspace) error
	GetWorkspace(ctx context.Context, owner scope.ScopeRef, id string) (Workspace, error)
	ListWorkspaces(ctx context.Context, owner scope.ScopeRef) ([]Workspace, error)
	UpdateWorkspace(ctx context.Context, ws Workspace, expectedRevision int64) (Workspace, error)

	// PutToolPolicy inserts a policy record when expectedRevision==0 (failing
	// with ErrConflict if one already exists) or updates strictly when the
	// stored revision equals expectedRevision.
	PutToolPolicy(ctx context.Context, rec ToolPolicyRecord, expectedRevision int64) (ToolPolicyRecord, error)
	// DeleteToolPolicy clears one explicit override so inheritance resumes.
	DeleteToolPolicy(ctx context.Context, owner scope.ScopeRef, workspaceID, toolName string) error
	// ReadToolPoliciesBatch loads matching records across all supplied scopes
	// (zero ScopeRef represents the Global layer) and toolNames in a single batch
	// query, returning a monotonic policyVersion bumped on every mutation.
	ReadToolPoliciesBatch(ctx context.Context, scopes []scope.ScopeRef, workspaceID string, toolNames []string) ([]ToolPolicyRecord, uint64, error)

	CreateMCPConnection(ctx context.Context, conn MCPConnection) error
	GetMCPConnection(ctx context.Context, owner scope.ScopeRef, id string) (MCPConnection, error)
	ListMCPConnections(ctx context.Context, owner scope.ScopeRef, workspaceID string) ([]MCPConnection, error)
	UpdateMCPConnection(ctx context.Context, conn MCPConnection, expectedRevision int64) (MCPConnection, error)
	DeleteMCPConnection(ctx context.Context, owner scope.ScopeRef, id string) error

	// CountActiveData counts workspaces, non-global policies, and MCP connections
	// owned by owner to block unsafe downgrade or module removal.
	CountActiveData(ctx context.Context, owner scope.ScopeRef) (int64, error)
}
