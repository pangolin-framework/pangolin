package aiworkspace

import (
	"context"
	"slices"
	"sync"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type wsKey struct {
	owner scope.ScopeRef
	id    string
}

type policyKey struct {
	owner       scope.ScopeRef
	workspaceID string
	toolName    string
}

// MemoryStore is an in-memory Store suitable for unit tests and local assembly.
type MemoryStore struct {
	mu            sync.RWMutex
	workspaces    map[wsKey]Workspace
	policies      map[policyKey]ToolPolicyRecord
	connections   map[wsKey]MCPConnection
	policyVersion uint64
}

// NewMemoryStore constructs an isolated MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		workspaces:  map[wsKey]Workspace{},
		policies:    map[policyKey]ToolPolicyRecord{},
		connections: map[wsKey]MCPConnection{},
	}
}

func (m *MemoryStore) CreateWorkspace(_ context.Context, ws Workspace) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := wsKey{owner: ws.Owner, id: ws.ID}
	if _, exists := m.workspaces[k]; exists {
		return ErrConflict
	}
	ws.Revision = 1
	m.workspaces[k] = cloneWorkspace(ws)
	m.policyVersion++
	return nil
}

func (m *MemoryStore) GetWorkspace(_ context.Context, owner scope.ScopeRef, id string) (Workspace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, ok := m.workspaces[wsKey{owner: owner, id: id}]
	if !ok {
		return Workspace{}, ErrNotFound
	}
	return cloneWorkspace(ws), nil
}

func (m *MemoryStore) ListWorkspaces(_ context.Context, owner scope.ScopeRef) ([]Workspace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Workspace
	for k, ws := range m.workspaces {
		if k.owner == owner {
			out = append(out, cloneWorkspace(ws))
		}
	}
	return out, nil
}

func (m *MemoryStore) UpdateWorkspace(_ context.Context, ws Workspace, expectedRevision int64) (Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := wsKey{owner: ws.Owner, id: ws.ID}
	cur, ok := m.workspaces[k]
	if !ok {
		return Workspace{}, ErrNotFound
	}
	if cur.Revision != expectedRevision {
		return Workspace{}, ErrConflict
	}
	ws.Revision = cur.Revision + 1
	m.workspaces[k] = cloneWorkspace(ws)
	m.policyVersion++
	return cloneWorkspace(ws), nil
}

func (m *MemoryStore) PutToolPolicy(_ context.Context, rec ToolPolicyRecord, expectedRevision int64) (ToolPolicyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := policyKey{owner: rec.Scope, workspaceID: rec.WorkspaceID, toolName: rec.ToolName}
	cur, exists := m.policies[k]
	if expectedRevision == 0 {
		if exists {
			return ToolPolicyRecord{}, ErrConflict
		}
		rec.Revision = 1
	} else {
		if !exists {
			return ToolPolicyRecord{}, ErrNotFound
		}
		if cur.Revision != expectedRevision {
			return ToolPolicyRecord{}, ErrConflict
		}
		rec.Revision = cur.Revision + 1
	}
	m.policies[k] = cloneToolPolicyRecord(rec)
	m.policyVersion++
	return cloneToolPolicyRecord(rec), nil
}

func (m *MemoryStore) DeleteToolPolicy(_ context.Context, owner scope.ScopeRef, workspaceID, toolName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := policyKey{owner: owner, workspaceID: workspaceID, toolName: toolName}
	if _, exists := m.policies[k]; !exists {
		return ErrNotFound
	}
	delete(m.policies, k)
	m.policyVersion++
	return nil
}

func (m *MemoryStore) ReadToolPoliciesBatch(_ context.Context, scopes []scope.ScopeRef, workspaceID string, toolNames []string) ([]ToolPolicyRecord, uint64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	scopeSet := make(map[scope.ScopeRef]struct{}, len(scopes))
	for _, sc := range scopes {
		scopeSet[sc] = struct{}{}
	}
	toolSet := make(map[string]struct{}, len(toolNames))
	for _, tn := range toolNames {
		toolSet[tn] = struct{}{}
	}
	var out []ToolPolicyRecord
	for k, rec := range m.policies {
		if _, ok := scopeSet[k.owner]; !ok {
			continue
		}
		if k.workspaceID != "" && k.workspaceID != workspaceID {
			continue
		}
		if len(toolSet) > 0 {
			if _, ok := toolSet[k.toolName]; !ok && k.toolName != WildcardToolName {
				continue
			}
		}
		out = append(out, cloneToolPolicyRecord(rec))
	}
	// Ensure deterministic slice copy even if empty.
	return slices.Clone(out), m.policyVersion, nil
}

func (m *MemoryStore) CreateMCPConnection(_ context.Context, conn MCPConnection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := wsKey{owner: conn.Owner, id: conn.ID}
	if _, exists := m.connections[k]; exists {
		return ErrConflict
	}
	conn.Revision = 1
	m.connections[k] = cloneMCPConnection(conn)
	return nil
}

func (m *MemoryStore) GetMCPConnection(_ context.Context, owner scope.ScopeRef, id string) (MCPConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.connections[wsKey{owner: owner, id: id}]
	if !ok {
		return MCPConnection{}, ErrNotFound
	}
	return cloneMCPConnection(c), nil
}

func (m *MemoryStore) ListMCPConnections(_ context.Context, owner scope.ScopeRef, workspaceID string) ([]MCPConnection, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []MCPConnection
	for k, c := range m.connections {
		if k.owner != owner {
			continue
		}
		if workspaceID != "" && c.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, cloneMCPConnection(c))
	}
	return out, nil
}

func (m *MemoryStore) UpdateMCPConnection(_ context.Context, conn MCPConnection, expectedRevision int64) (MCPConnection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := wsKey{owner: conn.Owner, id: conn.ID}
	cur, ok := m.connections[k]
	if !ok {
		return MCPConnection{}, ErrNotFound
	}
	if cur.Revision != expectedRevision {
		return MCPConnection{}, ErrConflict
	}
	conn.Revision = cur.Revision + 1
	m.connections[k] = cloneMCPConnection(conn)
	return cloneMCPConnection(conn), nil
}

func (m *MemoryStore) DeleteMCPConnection(_ context.Context, owner scope.ScopeRef, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := wsKey{owner: owner, id: id}
	if _, ok := m.connections[k]; !ok {
		return ErrNotFound
	}
	delete(m.connections, k)
	return nil
}

func (m *MemoryStore) CountActiveData(_ context.Context, owner scope.ScopeRef) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var count int64
	for k := range m.workspaces {
		if k.owner == owner {
			count++
		}
	}
	for k := range m.policies {
		if k.owner == owner {
			count++
		}
	}
	for k := range m.connections {
		if k.owner == owner {
			count++
		}
	}
	return count, nil
}
