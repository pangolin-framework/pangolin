package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionRecordsRead   = "audit.records.read"
	PermissionRecordsExport = "audit.records.export"
	PermissionChainVerify   = "audit.chain.verify"
	PermissionArchiveManage = "audit.archive.manage"

	GenesisHash = "GENESIS"
)

var (
	// ErrTampered indicates SHA-256 hash chain verification detected modification or missing rows.
	ErrTampered = errors.New("AUDIT_CHAIN_TAMPERED")
	// ErrArchiveVerifyFailed indicates archive checksum verification failed before deletion.
	ErrArchiveVerifyFailed = errors.New("AUDIT_ARCHIVE_VERIFY_FAILED")
)

// RegisterPermissions declares audit management permissions in policy.DefinitionBuilder.
func RegisterPermissions(b *policy.DefinitionBuilder) error {
	if b == nil {
		return ErrInvalid
	}
	b.AddGroup(policy.PermissionGroup{
		Name:        "audit",
		DisplayName: "Audit Logs",
		Description: "Query, export, verify hash chains, and archive audit records.",
	})
	for _, def := range []policy.PermissionDefinition{
		{Code: PermissionRecordsRead, Group: "audit", DisplayName: "Read Audit Records"},
		{Code: PermissionRecordsExport, Group: "audit", DisplayName: "Export Audit Records"},
		{Code: PermissionChainVerify, Group: "audit", DisplayName: "Verify Audit Hash Chain"},
		{Code: PermissionArchiveManage, Group: "audit", DisplayName: "Archive Audit Records"},
	} {
		b.Add(def)
	}
	return nil
}

//go:embed migrations_chain_postgres/*.sql
var migrationsChainPostgres embed.FS

//go:embed migrations_chain_mysql/*.sql
var migrationsChainMySQL embed.FS

//go:embed migrations_chain_sqlite/*.sql
var migrationsChainSQLite embed.FS

// ChainMigrationsFor returns the optional v0.4.0 audit hash-chain & archival
// migration (4700004_audit_chain.sql) for engine.
func ChainMigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsChainMySQL, "migrations_chain_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsChainSQLite, "migrations_chain_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsChainPostgres, "migrations_chain_postgres")
		return sub
	}
}

// StoredRecord represents one persisted audit record plus optional hash-chain metadata.
type StoredRecord struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	ScopeKind     string    `json:"scope_kind"`
	ScopeID       string    `json:"scope_id"`
	PrincipalKind string    `json:"principal_kind"`
	PrincipalID   string    `json:"principal_id"`
	Action        string    `json:"action"`
	Resource      string    `json:"resource"`
	Result        string    `json:"result"`
	Trace         string    `json:"trace"`
	DurationNS    int64     `json:"duration_ns"`
	At            time.Time `json:"at"`
	Seq           int64     `json:"seq,omitempty"`
	PrevHash      string    `json:"prev_hash,omitempty"`
	EntryHash     string    `json:"entry_hash,omitempty"`
	IsBoundary    bool      `json:"is_boundary,omitempty"`
}

// ComputeEntryHash computes the deterministic SHA-256 hash-chain link for rec.
func ComputeEntryHash(seq int64, prevHash string, rec StoredRecord) string {
	// Normalize timestamp to UTC microseconds so PostgreSQL, MySQL DATETIME(6),
	// and SQLite produce bit-identical hashes across all 3 database engines.
	atMicros := rec.At.UTC().UnixMicro()
	canonical := strings.Join([]string{
		strconv.FormatInt(seq, 10),
		prevHash,
		rec.ID,
		rec.TenantID,
		rec.ScopeKind,
		rec.ScopeID,
		rec.PrincipalKind,
		rec.PrincipalID,
		rec.Action,
		rec.Resource,
		rec.Result,
		rec.Trace,
		strconv.FormatInt(rec.DurationNS, 10),
		strconv.FormatInt(atMicros, 10),
	}, "\x1f")
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// QueryFilter filters paginated audit queries within the active tenant/scope.
type QueryFilter struct {
	Action      string
	Resource    string
	Result      string
	PrincipalID string
	From        *time.Time
	To          *time.Time
	Limit       int
	Offset      int
}

// QueryPage returns one page of matching audit records.
type QueryPage struct {
	Records []StoredRecord `json:"records"`
	Total   int64          `json:"total"`
	Limit   int            `json:"limit"`
	Offset  int            `json:"offset"`
}

// ChainReport summarizes SHA-256 hash-chain integrity verification for a tenant.
type ChainReport struct {
	TenantID      string `json:"tenant_id"`
	Valid         bool   `json:"valid"`
	VerifiedCount int64  `json:"verified_count"`
	FirstSeq      int64  `json:"first_seq,omitempty"`
	LastSeq       int64  `json:"last_seq,omitempty"`
	LastHash      string `json:"last_hash,omitempty"`
	BrokenAtSeq   int64  `json:"broken_at_seq,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// ArchiveSink writes and reads back exported JSONL audit archive bundles so
// ArchiveBefore can verify row-by-row integrity before deleting live DB rows.
type ArchiveSink interface {
	Write(ctx context.Context, archiveID string, data []byte) error
	Read(ctx context.Context, archiveID string) ([]byte, error)
}

// ArchiveResult summarizes one retention archival operation.
type ArchiveResult struct {
	ArchiveID       string    `json:"archive_id"`
	ArchivedCount   int64     `json:"archived_count"`
	FirstSeq        int64     `json:"first_seq"`
	LastSeq         int64     `json:"last_seq"`
	ArchiveSHA256   string    `json:"archive_sha256"`
	BoundaryRecord  string    `json:"boundary_record_id"`
	Cutoff          time.Time `json:"cutoff"`
}

// Manager provides hash-chained audit recording, paginated query, JSONL/CSV
// export, tamper-evident verification, retention archival, and deduplicated
// self-auditing of audit log reads across PostgreSQL, MySQL 8.4, and SQLite.
type Manager struct {
	DB                  *sql.DB
	Dialect             dbport.Dialect
	HashChainEnabled    bool
	SelfAuditDedup      time.Duration
	Clock               func() time.Time

	dedupMu   sync.Mutex
	dedupSeen map[string]time.Time
}

// ManagerOption configures audit Manager.
type ManagerOption func(*Manager)

// WithHashChain enables SHA-256 hash chaining on RecordChained writes.
func WithHashChain(enabled bool) ManagerOption {
	return func(m *Manager) { m.HashChainEnabled = enabled }
}

// WithSelfAuditDedupWindow sets the short deduplication window for audit-read
// self-auditing (default 30s; 0 disables deduplication).
func WithSelfAuditDedupWindow(d time.Duration) ManagerOption {
	return func(m *Manager) { m.SelfAuditDedup = d }
}

// WithManagerClock overrides the clock for deterministic testing.
func WithManagerClock(now func() time.Time) ManagerOption {
	return func(m *Manager) {
		if now != nil {
			m.Clock = now
		}
	}
}

// NewManager constructs an audit Manager for db and dialect.
func NewManager(db *sql.DB, dialect dbport.Dialect, opts ...ManagerOption) (*Manager, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", ErrInvalid)
	}
	m := &Manager{
		DB:             db,
		Dialect:        dialect.Effective(),
		SelfAuditDedup: 30 * time.Second,
		dedupSeen:      make(map[string]time.Time),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m, nil
}

func (m *Manager) now() time.Time {
	if m.Clock != nil {
		return m.Clock().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func (m *Manager) recordsTable() string { return m.Dialect.Effective().Table("pangolin_audit", "records") }
func (m *Manager) headsTable() string   { return m.Dialect.Effective().Table("pangolin_audit", "chain_heads") }
func (m *Manager) linksTable() string   { return m.Dialect.Effective().Table("pangolin_audit", "chain_links") }
func (m *Manager) archivesTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "archives")
}

// Record persists an audit record and, when HashChainEnabled is true, appends
// it atomically to the tenant's SHA-256 hash chain.
// For SQLite multi-writer serialization, configure the DSN with _txlock=immediate.
func (m *Manager) Record(ctx context.Context, r Record) (StoredRecord, error) {
	if ctx == nil || !valid(r) {
		return StoredRecord{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return StoredRecord{}, scope.ErrDenied
	}
	return m.recordWithBinding(ctx, b, r, false, "")
}

func (m *Manager) recordWithBinding(ctx context.Context, b scope.ScopeBinding, r Record, isBoundary bool, boundaryMeta string) (StoredRecord, error) {
	now := m.now()
	rec := StoredRecord{
		ID:            rand.Text(),
		TenantID:      b.Ref.TenantID,
		ScopeKind:     b.Ref.Kind,
		ScopeID:       b.Ref.ID,
		PrincipalKind: b.Principal.Kind,
		PrincipalID:   b.Principal.ID,
		Action:        r.Action,
		Resource:      r.Resource,
		Result:        r.Result,
		Trace:         r.Trace,
		DurationNS:    int64(r.Duration),
		At:            now,
		IsBoundary:    isBoundary,
	}

	//archguard:allow-raw-sql reason=infrastructure-audit-hash-chain-tx
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return StoredRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := m.insertRecordTx(ctx, tx, &rec, isBoundary, boundaryMeta); err != nil {
		return StoredRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return StoredRecord{}, err
	}
	return rec, nil
}

func (m *Manager) insertRecordTx(ctx context.Context, tx *sql.Tx, rec *StoredRecord, isBoundary bool, boundaryMeta string) error {
	d := m.Dialect.Effective()
	ts := dbport.TimestampParam(d, rec.At)

	qRec := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, principal_kind, principal_id, action, resource, result, trace, duration_ns, at) VALUES (%s)",
		m.recordsTable(), d.Placeholders(1, 12),
	)
	if _, err := tx.ExecContext(ctx, qRec,
		rec.ID, rec.TenantID, rec.ScopeKind, rec.ScopeID,
		rec.PrincipalKind, rec.PrincipalID, rec.Action, rec.Resource,
		rec.Result, rec.Trace, rec.DurationNS, ts,
	); err != nil {
		return err
	}

	if !m.HashChainEnabled {
		return nil
	}

	// Ensure head row exists idempotently, then lock it (FOR UPDATE on PG/MySQL; immediate lock on SQLite).
	initSQL := d.InsertIgnoreSQL(
		m.headsTable(),
		[]string{"tenant_id", "last_seq", "last_hash", "updated_at"},
	)
	if _, err := tx.ExecContext(ctx, initSQL, rec.TenantID, int64(0), GenesisHash, ts); err != nil {
		return err
	}

	lockSuffix := ""
	if d.Engine != dbport.EngineSQLite {
		lockSuffix = " FOR UPDATE"
	}
	qHead := fmt.Sprintf("SELECT last_seq, last_hash FROM %s WHERE tenant_id = %s%s", m.headsTable(), d.Placeholder(1), lockSuffix)
	var lastSeq int64
	var lastHash string
	if err := tx.QueryRowContext(ctx, qHead, rec.TenantID).Scan(&lastSeq, &lastHash); err != nil {
		return err
	}

	rec.Seq = lastSeq + 1
	rec.PrevHash = lastHash
	rec.EntryHash = ComputeEntryHash(rec.Seq, rec.PrevHash, *rec)

	qLink := fmt.Sprintf(
		"INSERT INTO %s (record_id, tenant_id, seq, prev_hash, entry_hash, is_boundary, boundary_meta) VALUES (%s)",
		m.linksTable(), d.Placeholders(1, 7),
	)
	if _, err := tx.ExecContext(ctx, qLink, rec.ID, rec.TenantID, rec.Seq, rec.PrevHash, rec.EntryHash, isBoundary, boundaryMeta); err != nil {
		return err
	}

	qUpdHead := fmt.Sprintf(
		"UPDATE %s SET last_seq = %s, last_hash = %s, updated_at = %s WHERE tenant_id = %s",
		m.headsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err := tx.ExecContext(ctx, qUpdHead, rec.Seq, rec.EntryHash, ts, rec.TenantID)
	return err
}

func (m *Manager) selfAuditRead(ctx context.Context, b scope.ScopeBinding, action, filterSig string) {
	now := m.now()
	dedupKey := b.Ref.TenantID + "|" + b.Principal.ID + "|" + action + "|" + filterSig
	if m.SelfAuditDedup > 0 {
		m.dedupMu.Lock()
		if exp, ok := m.dedupSeen[dedupKey]; ok && now.Before(exp) {
			m.dedupMu.Unlock()
			return
		}
		m.dedupSeen[dedupKey] = now.Add(m.SelfAuditDedup)
		m.dedupMu.Unlock()
	}
	_, _ = m.recordWithBinding(ctx, b, Record{
		Action:   action,
		Resource: "audit.records",
		Result:   "allowed",
		Trace:    "self-audit",
		Duration: 0,
	}, false, "")
}

// Query returns paginated audit records for the active tenant/scope and records
// a short-window deduplicated self-audit event.
func (m *Manager) Query(ctx context.Context, f QueryFilter) (QueryPage, error) {
	if ctx == nil {
		return QueryPage{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return QueryPage{}, scope.ErrDenied
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := max(0, f.Offset)

	d := m.Dialect.Effective()
	where := []string{
		fmt.Sprintf("r.tenant_id = %s", d.Placeholder(1)),
		fmt.Sprintf("r.scope_kind = %s", d.Placeholder(2)),
		fmt.Sprintf("r.scope_id = %s", d.Placeholder(3)),
	}
	args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID}
	nextIdx := 4
	addCond := func(col, op string, val any) {
		where = append(where, fmt.Sprintf("%s %s %s", col, op, d.Placeholder(nextIdx)))
		args = append(args, val)
		nextIdx++
	}
	if f.Action != "" {
		addCond("r.action", "=", f.Action)
	}
	if f.Resource != "" {
		addCond("r.resource", "=", f.Resource)
	}
	if f.Result != "" {
		addCond("r.result", "=", f.Result)
	}
	if f.PrincipalID != "" {
		addCond("r.principal_id", "=", f.PrincipalID)
	}
	if f.From != nil {
		addCond("r.at", ">=", dbport.TimestampParam(d, f.From.UTC()))
	}
	if f.To != nil {
		addCond("r.at", "<=", dbport.TimestampParam(d, f.To.UTC()))
	}
	whereSQL := strings.Join(where, " AND ")

	qCount := fmt.Sprintf("SELECT COUNT(*) FROM %s r WHERE %s", m.recordsTable(), whereSQL)
	var total int64
	if err := m.DB.QueryRowContext(ctx, qCount, args...).Scan(&total); err != nil {
		return QueryPage{}, err
	}

	var qRows string
	if m.HashChainEnabled {
		qRows = fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, "+
				"COALESCE(l.seq, 0), COALESCE(l.prev_hash, ''), COALESCE(l.entry_hash, ''), COALESCE(l.is_boundary, %s) "+
				"FROM %s r LEFT JOIN %s l ON l.record_id = r.id WHERE %s ORDER BY r.at DESC, r.id DESC LIMIT %s OFFSET %s",
			boolFalseLiteral(d), m.recordsTable(), m.linksTable(), whereSQL, d.Placeholder(nextIdx), d.Placeholder(nextIdx+1),
		)
	} else {
		qRows = fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at "+
				"FROM %s r WHERE %s ORDER BY r.at DESC, r.id DESC LIMIT %s OFFSET %s",
			m.recordsTable(), whereSQL, d.Placeholder(nextIdx), d.Placeholder(nextIdx+1),
		)
	}
	rowArgs := append(append([]any{}, args...), limit, offset)
	rows, err := m.DB.QueryContext(ctx, qRows, rowArgs...)
	if err != nil {
		return QueryPage{}, err
	}
	defer rows.Close()

	records := make([]StoredRecord, 0, limit)
	for rows.Next() {
		rec, err := scanStoredRecord(rows, m.HashChainEnabled)
		if err != nil {
			return QueryPage{}, err
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return QueryPage{}, err
	}

	// Self-audit the read after query completes (deduplicated within short window).
	filterSig := fmt.Sprintf("%s|%s|%s|%s", f.Action, f.Resource, f.Result, f.PrincipalID)
	m.selfAuditRead(ctx, b, "audit.records.read", filterSig)

	return QueryPage{Records: records, Total: total, Limit: limit, Offset: offset}, nil
}

// Export writes matching audit records as JSONL ("jsonl") or CSV ("csv") to w
// and records a deduplicated self-audit export event.
func (m *Manager) Export(ctx context.Context, f QueryFilter, format string, w io.Writer) (int, error) {
	if w == nil || (format != "jsonl" && format != "csv") {
		return 0, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if f.Limit <= 0 {
		f.Limit = 500
	}
	// Temporarily suppress inner Query self-audit so Export logs its own action.
	savedDedup := m.SelfAuditDedup
	page, err := m.queryNoSelfAudit(ctx, b, f)
	if err != nil {
		return 0, err
	}
	_ = savedDedup

	switch format {
	case "jsonl":
		enc := json.NewEncoder(w)
		for _, rec := range page.Records {
			if err := enc.Encode(rec); err != nil {
				return 0, err
			}
		}
	case "csv":
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id", "action", "resource", "result", "trace", "duration_ns", "at", "seq", "entry_hash"})
		for _, rec := range page.Records {
			_ = cw.Write([]string{
				rec.ID, rec.TenantID, rec.ScopeKind, rec.ScopeID,
				rec.PrincipalKind, rec.PrincipalID, rec.Action, rec.Resource,
				rec.Result, rec.Trace, strconv.FormatInt(rec.DurationNS, 10),
				rec.At.UTC().Format(time.RFC3339Nano),
				strconv.FormatInt(rec.Seq, 10), rec.EntryHash,
			})
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return 0, err
		}
	}
	m.selfAuditRead(ctx, b, "audit.records.export", format+"|"+f.Action+"|"+f.Resource)
	return len(page.Records), nil
}

func (m *Manager) queryNoSelfAudit(ctx context.Context, b scope.ScopeBinding, f QueryFilter) (QueryPage, error) {
	orig := m.SelfAuditDedup
	// Pre-mark dedup key so Query skips emitting audit.records.read.
	filterSig := fmt.Sprintf("%s|%s|%s|%s", f.Action, f.Resource, f.Result, f.PrincipalID)
	dedupKey := b.Ref.TenantID + "|" + b.Principal.ID + "|audit.records.read|" + filterSig
	m.dedupMu.Lock()
	if orig <= 0 {
		m.SelfAuditDedup = time.Second
	}
	m.dedupSeen[dedupKey] = m.now().Add(time.Minute)
	m.dedupMu.Unlock()
	defer func() {
		m.dedupMu.Lock()
		m.SelfAuditDedup = orig
		m.dedupMu.Unlock()
	}()
	return m.Query(ctx, f)
}

// VerifyChain checks the SHA-256 hash chain for tenantID from the earliest
// remaining link (either seq=1/GENESIS or an archival boundary anchor) through
// the latest link, detecting row modification, hash mismatch, or sequence gaps.
func (m *Manager) VerifyChain(ctx context.Context, tenantID string) (ChainReport, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return ChainReport{}, ErrInvalid
	}
	d := m.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, "+
			"l.seq, l.prev_hash, l.entry_hash, l.is_boundary "+
			"FROM %s l INNER JOIN %s r ON r.id = l.record_id WHERE l.tenant_id = %s ORDER BY l.seq ASC",
		m.linksTable(), m.recordsTable(), d.Placeholder(1),
	)
	rows, err := m.DB.QueryContext(ctx, q, tenantID)
	if err != nil {
		return ChainReport{}, err
	}
	defer rows.Close()

	rep := ChainReport{TenantID: tenantID, Valid: true}
	// Check if an archive already pruned an earlier prefix [1..archivedLastSeq].
	var archivedLastSeq int64
	qArch := fmt.Sprintf("SELECT COALESCE(MAX(last_seq), 0) FROM %s WHERE tenant_id = %s", m.archivesTable(), d.Placeholder(1))
	_ = m.DB.QueryRowContext(ctx, qArch, tenantID).Scan(&archivedLastSeq)

	var expectedSeq int64
	var expectedPrev string
	first := true

	for rows.Next() {
		rec, err := scanStoredRecord(rows, true)
		if err != nil {
			return ChainReport{}, err
		}
		if first {
			first = false
			rep.FirstSeq = rec.Seq
			if rec.IsBoundary || (archivedLastSeq > 0 && rec.Seq == archivedLastSeq+1) {
				// Boundary record or first live record immediately following an archived prefix.
				expectedSeq = rec.Seq
				expectedPrev = rec.PrevHash
			} else {
				expectedSeq = 1
				expectedPrev = GenesisHash
			}
		}
		if rec.Seq != expectedSeq {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = fmt.Sprintf("sequence gap: expected %d, got %d", expectedSeq, rec.Seq)
			return rep, nil
		}
		if rec.PrevHash != expectedPrev {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = "prev_hash mismatch"
			return rep, nil
		}
		computed := ComputeEntryHash(rec.Seq, rec.PrevHash, rec)
		if computed != rec.EntryHash {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = "entry_hash tamper detected"
			return rep, nil
		}
		rep.VerifiedCount++
		rep.LastSeq = rec.Seq
		rep.LastHash = rec.EntryHash
		expectedSeq = rec.Seq + 1
		expectedPrev = rec.EntryHash
	}
	if err := rows.Err(); err != nil {
		return ChainReport{}, err
	}
	return rep, nil
}

// ArchiveBefore exports all records for tenantID older than cutoff to sink,
// reads back and verifies every row checksum against the database snapshot,
// then atomically deletes archived rows and writes a chained boundary event.
func (m *Manager) ArchiveBefore(ctx context.Context, tenantID string, cutoff time.Time, sink ArchiveSink) (ArchiveResult, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || sink == nil {
		return ArchiveResult{}, ErrInvalid
	}
	d := m.Dialect.Effective()
	tsCut := dbport.TimestampParam(d, cutoff.UTC())

	var q string
	if m.HashChainEnabled {
		q = fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, "+
				"COALESCE(l.seq, 0), COALESCE(l.prev_hash, ''), COALESCE(l.entry_hash, ''), COALESCE(l.is_boundary, %s) "+
				"FROM %s r LEFT JOIN %s l ON l.record_id = r.id WHERE r.tenant_id = %s AND r.at < %s ORDER BY COALESCE(l.seq, 0) ASC, r.at ASC",
			boolFalseLiteral(d), m.recordsTable(), m.linksTable(), d.Placeholder(1), d.Placeholder(2),
		)
	} else {
		q = fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at "+
				"FROM %s r WHERE r.tenant_id = %s AND r.at < %s ORDER BY r.at ASC",
			m.recordsTable(), d.Placeholder(1), d.Placeholder(2),
		)
	}
	rows, err := m.DB.QueryContext(ctx, q, tenantID, tsCut)
	if err != nil {
		return ArchiveResult{}, err
	}
	var batch []StoredRecord
	for rows.Next() {
		rec, err := scanStoredRecord(rows, m.HashChainEnabled)
		if err != nil {
			_ = rows.Close()
			return ArchiveResult{}, err
		}
		batch = append(batch, rec)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return ArchiveResult{}, err
	}
	if len(batch) == 0 {
		return ArchiveResult{Cutoff: cutoff.UTC()}, nil
	}

	// 1. Serialize JSONL archive payload and write to sink.
	archiveID := "arch-" + rand.Text()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, rec := range batch {
		if err := enc.Encode(rec); err != nil {
			return ArchiveResult{}, err
		}
	}
	expectedBytes := buf.Bytes()
	expectedSum := sha256.Sum256(expectedBytes)
	expectedHex := hex.EncodeToString(expectedSum[:])

	if err := sink.Write(ctx, archiveID, expectedBytes); err != nil {
		return ArchiveResult{}, err
	}

	// 2. Read back from sink and verify row-by-row integrity BEFORE deleting live DB rows.
	readBack, err := sink.Read(ctx, archiveID)
	if err != nil {
		return ArchiveResult{}, errors.Join(ErrArchiveVerifyFailed, err)
	}
	actualSum := sha256.Sum256(readBack)
	if hex.EncodeToString(actualSum[:]) != expectedHex {
		return ArchiveResult{}, fmt.Errorf("%w: archive digest mismatch", ErrArchiveVerifyFailed)
	}
	scanner := bufio.NewScanner(bytes.NewReader(readBack))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	verifiedRows := 0
	for scanner.Scan() {
		var decoded StoredRecord
		if err := json.Unmarshal(scanner.Bytes(), &decoded); err != nil {
			return ArchiveResult{}, errors.Join(ErrArchiveVerifyFailed, err)
		}
		if verifiedRows >= len(batch) || decoded.ID != batch[verifiedRows].ID || decoded.EntryHash != batch[verifiedRows].EntryHash {
			return ArchiveResult{}, fmt.Errorf("%w: row %d mismatch", ErrArchiveVerifyFailed, verifiedRows)
		}
		verifiedRows++
	}
	if err := scanner.Err(); err != nil || verifiedRows != len(batch) {
		return ArchiveResult{}, fmt.Errorf("%w: row count mismatch (%d != %d)", ErrArchiveVerifyFailed, verifiedRows, len(batch))
	}

	// 3. Same-transaction delete + write boundary anchor + record archive receipt.
	//archguard:allow-raw-sql reason=infrastructure-audit-archive-tx
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, rec := range batch {
		if m.HashChainEnabled {
			qDelLink := fmt.Sprintf("DELETE FROM %s WHERE record_id = %s", m.linksTable(), d.Placeholder(1))
			if _, err := tx.ExecContext(ctx, qDelLink, rec.ID); err != nil {
				return ArchiveResult{}, err
			}
		}
		qDelRec := fmt.Sprintf("DELETE FROM %s WHERE id = %s", m.recordsTable(), d.Placeholder(1))
		if _, err := tx.ExecContext(ctx, qDelRec, rec.ID); err != nil {
			return ArchiveResult{}, err
		}
	}

	boundaryRec := StoredRecord{
		ID:            rand.Text(),
		TenantID:      tenantID,
		ScopeKind:     "tenant",
		ScopeID:       tenantID,
		PrincipalKind: "service",
		PrincipalID:   "audit-archiver",
		Action:        "audit.archive.boundary",
		Resource:      archiveID,
		Result:        "archived",
		Trace:         archiveID,
		DurationNS:    0,
		At:            m.now(),
		IsBoundary:    true,
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"archive_id":     archiveID,
		"archived_count": len(batch),
		"first_seq":      batch[0].Seq,
		"last_seq":       batch[len(batch)-1].Seq,
		"archive_sha256": expectedHex,
	})
	if err := m.insertRecordTx(ctx, tx, &boundaryRec, true, string(metaJSON)); err != nil {
		return ArchiveResult{}, err
	}

	qArch := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, first_seq, last_seq, record_count, archive_sha256, cutoff_at, archived_at) VALUES (%s)",
		m.archivesTable(), d.Placeholders(1, 8),
	)
	if _, err := tx.ExecContext(ctx, qArch,
		archiveID, tenantID, batch[0].Seq, batch[len(batch)-1].Seq, int64(len(batch)),
		expectedHex, tsCut, dbport.TimestampParam(d, m.now()),
	); err != nil {
		return ArchiveResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return ArchiveResult{}, err
	}
	return ArchiveResult{
		ArchiveID:      archiveID,
		ArchivedCount:  int64(len(batch)),
		FirstSeq:       batch[0].Seq,
		LastSeq:        batch[len(batch)-1].Seq,
		ArchiveSHA256:  expectedHex,
		BoundaryRecord: boundaryRec.ID,
		Cutoff:         cutoff.UTC(),
	}, nil
}

func boolFalseLiteral(d dbport.Dialect) string {
	if d.Engine == dbport.EnginePostgres {
		return "false"
	}
	return "0"
}

func scanStoredRecord(rows *sql.Rows, withChain bool) (StoredRecord, error) {
	var rec StoredRecord
	var rawAt any
	if withChain {
		var rawBoundary any
		if err := rows.Scan(
			&rec.ID, &rec.TenantID, &rec.ScopeKind, &rec.ScopeID,
			&rec.PrincipalKind, &rec.PrincipalID, &rec.Action, &rec.Resource,
			&rec.Result, &rec.Trace, &rec.DurationNS, &rawAt,
			&rec.Seq, &rec.PrevHash, &rec.EntryHash, &rawBoundary,
		); err != nil {
			return StoredRecord{}, err
		}
		if b, err := dbport.ParseBool(rawBoundary); err == nil {
			rec.IsBoundary = b
		}
	} else {
		if err := rows.Scan(
			&rec.ID, &rec.TenantID, &rec.ScopeKind, &rec.ScopeID,
			&rec.PrincipalKind, &rec.PrincipalID, &rec.Action, &rec.Resource,
			&rec.Result, &rec.Trace, &rec.DurationNS, &rawAt,
		); err != nil {
			return StoredRecord{}, err
		}
	}
	if t, err := dbport.ParseTimestamp(rawAt); err == nil {
		rec.At = t.UTC()
	}
	return rec, nil
}
