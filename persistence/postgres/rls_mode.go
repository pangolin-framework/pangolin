package postgres

import "github.com/pangolin-framework/pangolin/persistence/database"

// RLSMode re-exports database.RLSMode for PostgreSQL Resource and role check APIs.
type RLSMode = database.RLSMode

const (
	// RLSEnforced enables transaction-local FORCE RLS and separated roles (default).
	RLSEnforced = database.RLSEnforced
	// RLSAppOnly disables transaction-local set_config and engine FORCE RLS checks.
	RLSAppOnly = database.RLSAppOnly
)
