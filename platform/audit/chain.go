package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionRecordsRead   = "audit.records.read"
	PermissionRecordsExport = "audit.records.export"
	PermissionChainVerify   = "audit.chain.verify"
	PermissionArchiveManage = "audit.archive.manage"

	GenesisHash = "GENESIS"

	maxSelfAuditDedupEntries = 4096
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

// StoredRecord represents one persisted audit record plus optional extra
// properties and hash-chain metadata.
type StoredRecord struct {
	ID            string                 `json:"id"`
	TenantID      string                 `json:"tenant_id"`
	ScopeKind     string                 `json:"scope_kind"`
	ScopeID       string                 `json:"scope_id"`
	PrincipalKind string                 `json:"principal_kind"`
	PrincipalID   string                 `json:"principal_id"`
	Action        string                 `json:"action"`
	Resource      string                 `json:"resource"`
	Result        string                 `json:"result"`
	Trace         string                 `json:"trace"`
	DurationNS    int64                  `json:"duration_ns"`
	At            time.Time              `json:"at"`
	Extra         domain.ExtraProperties `json:"extra_properties,omitzero"`
	Seq           int64                  `json:"seq,omitempty"`
	PrevHash      string                 `json:"prev_hash,omitempty"`
	EntryHash     string                 `json:"entry_hash,omitempty"`
	IsBoundary    bool                   `json:"is_boundary,omitempty"`
	BoundaryMeta  string                 `json:"boundary_meta,omitempty"`
}

// GetExtraProperties implements domain.HasExtraProperties.
func (r *StoredRecord) GetExtraProperties() *domain.ExtraProperties { return &r.Extra }

func writeLenPrefixed(h hash.Hash, s string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = h.Write(lenBuf[:])
	_, _ = io.WriteString(h, s)
}

// ComputeEntryHash computes the deterministic SHA-256 hash-chain link for rec.
// When rec.Extra is empty, the digest matches the v0.5.1 "pangolin-audit-v2"
// canonical encoding bit-for-bit. When rec.Extra is non-empty, "pangolin-audit-v3"
// commits to the canonical key-sorted JSON of rec.Extra as well.
func ComputeEntryHash(seq int64, prevHash string, rec StoredRecord) string {
	// Normalize timestamp to UTC microseconds so PostgreSQL, MySQL DATETIME(6),
	// and SQLite produce bit-identical hashes across all 3 database engines.
	// Canonical length-prefixed encoding guarantees injectivity even when
	// arbitrary control bytes (such as \x1f or \x00) appear in identifiers,
	// and commits to IsBoundary, BoundaryMeta, and ExtraProperties.
	atMicros := rec.At.UTC().UnixMicro()
	extraJSON := canonicalExtraJSON(rec.Extra)
	h := sha256.New()
	if extraJSON == "" {
		writeLenPrefixed(h, "pangolin-audit-v2")
	} else {
		writeLenPrefixed(h, "pangolin-audit-v3")
	}
	writeLenPrefixed(h, strconv.FormatInt(seq, 10))
	writeLenPrefixed(h, prevHash)
	writeLenPrefixed(h, rec.ID)
	writeLenPrefixed(h, rec.TenantID)
	writeLenPrefixed(h, rec.ScopeKind)
	writeLenPrefixed(h, rec.ScopeID)
	writeLenPrefixed(h, rec.PrincipalKind)
	writeLenPrefixed(h, rec.PrincipalID)
	writeLenPrefixed(h, rec.Action)
	writeLenPrefixed(h, rec.Resource)
	writeLenPrefixed(h, rec.Result)
	writeLenPrefixed(h, rec.Trace)
	writeLenPrefixed(h, strconv.FormatInt(rec.DurationNS, 10))
	writeLenPrefixed(h, strconv.FormatInt(atMicros, 10))
	writeLenPrefixed(h, strconv.FormatBool(rec.IsBoundary))
	writeLenPrefixed(h, rec.BoundaryMeta)
	if extraJSON != "" {
		writeLenPrefixed(h, extraJSON)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// QueryFilter filters paginated audit queries within the active tenant/scope.
type QueryFilter struct {
	Action      string
	Actions     []string
	Resource    string
	Result      string
	PrincipalID string
	Attributes  map[string]string
	From        *time.Time
	To          *time.Time
	Limit       int
	Offset      int
	Cursor      string
	Order       SortOrder
}

// QueryPage returns one page of matching audit records.
type QueryPage struct {
	Records    []StoredRecord `json:"records"`
	Total      int64          `json:"total"`
	Limit      int            `json:"limit"`
	Offset     int            `json:"offset"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// ChainReport summarizes SHA-256 hash-chain integrity verification for a tenant.
type ChainReport struct {
	TenantID           string `json:"tenant_id"`
	Valid              bool   `json:"valid"`
	VerifiedCount      int64  `json:"verified_count"`
	FirstSeq           int64  `json:"first_seq,omitempty"`
	LastSeq            int64  `json:"last_seq,omitempty"`
	LastHash           string `json:"last_hash,omitempty"`
	ArchivedThroughSeq int64  `json:"archived_through_seq,omitempty"`
	ArchivedArchiveID  string `json:"archived_archive_id,omitempty"`
	BrokenAtSeq        int64  `json:"broken_at_seq,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// ArchiveChainReport summarizes end-to-end verification across archived JSONL
// bundles and their hash-chain continuity into live audit chain links.
type ArchiveChainReport struct {
	TenantID        string `json:"tenant_id"`
	Valid           bool   `json:"valid"`
	ArchiveCount    int    `json:"archive_count"`
	VerifiedCount   int64  `json:"verified_count"`
	FirstSeq        int64  `json:"first_seq,omitempty"`
	LastSeq         int64  `json:"last_seq,omitempty"`
	LastHash        string `json:"last_hash,omitempty"`
	LiveFirstSeq    int64  `json:"live_first_seq,omitempty"`
	LinkedToLive    bool   `json:"linked_to_live"`
	BrokenArchiveID string `json:"broken_archive_id,omitempty"`
	BrokenAtSeq     int64  `json:"broken_at_seq,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// ArchiveSink writes and reads back exported JSONL audit archive bundles so
// ArchiveBefore can verify row-by-row integrity before deleting live DB rows.
type ArchiveSink interface {
	Write(ctx context.Context, archiveID string, data []byte) error
	Read(ctx context.Context, archiveID string) ([]byte, error)
}

// ArchiveResult summarizes one retention archival operation.
type ArchiveResult struct {
	ArchiveID      string    `json:"archive_id"`
	ArchivedCount  int64     `json:"archived_count"`
	FirstSeq       int64     `json:"first_seq"`
	LastSeq        int64     `json:"last_seq"`
	ArchiveSHA256  string    `json:"archive_sha256"`
	BoundaryRecord string    `json:"boundary_record_id"`
	Cutoff         time.Time `json:"cutoff"`
}

// Manager provides hash-chained audit recording, paginated query, JSONL/CSV
// export, tamper-evident verification, retention archival, and deduplicated
// self-auditing of audit log reads across PostgreSQL, MySQL 8.4, and SQLite.
type Manager struct {
	DB               *sql.DB
	Dialect          dbport.Dialect
	HashChainEnabled bool
	SelfAuditDedup   time.Duration
	Clock            clock.Clock
	RLSMode          dbport.RLSMode

	indexedProperties   []string
	enrichers           []Enricher
	extensionMgr        *domain.ExtensionManager
	extraSensitiveKeys  map[string]struct{}
	extraRedactor       ExtraRedactor
	maxExtraBytes       int
	writeHooks          []WriteHook
	entryHasher         EntryHasher
	legacyVerifyHashers []EntryHasher
	customGenesis       string
	hasCustomGenesis    bool
	csvExtraColumns     []string

	dedupMu   sync.Mutex
	dedupSeen map[string]time.Time
}

// ManagerOption configures audit Manager.
type ManagerOption func(*Manager)

// WithHashChain enables SHA-256 hash chaining on Record writes.
func WithHashChain(enabled bool) ManagerOption {
	return func(m *Manager) { m.HashChainEnabled = enabled }
}

// WithSelfAuditDedupWindow sets the short deduplication window for audit-read
// self-auditing (default 30s; 0 disables deduplication).
func WithSelfAuditDedupWindow(d time.Duration) ManagerOption {
	return func(m *Manager) { m.SelfAuditDedup = d }
}

// WithManagerClock overrides the clock for deterministic testing.
func WithManagerClock(c clock.Clock) ManagerOption {
	return func(m *Manager) {
		if c != nil {
			m.Clock = c
		}
	}
}

// WithRLSMode configures whether PostgreSQL standalone audit transactions
// execute transaction-local set_config calls (default RLSEnforced).
func WithRLSMode(mode dbport.RLSMode) ManagerOption {
	return func(m *Manager) {
		m.RLSMode = mode
	}
}

func (m *Manager) effectiveRLSMode() dbport.RLSMode {
	if m.RLSMode != "" {
		return m.RLSMode.Effective()
	}
	return m.Dialect.EffectiveRLSMode()
}

// WithIndexedProperties declares top-level ExtraProperties keys whose scalar
// values are extracted into the cross-DB record_attributes B-Tree index table
// inside the same transaction as the audit record write.
func WithIndexedProperties(keys ...string) ManagerOption {
	return func(m *Manager) {
		combined := append([]string{}, m.indexedProperties...)
		for _, k := range keys {
			tk := strings.TrimSpace(k)
			if tk != "" && len(tk) <= maxAttrKeyLength {
				combined = append(combined, tk)
			}
		}
		m.indexedProperties = dedupStrings(combined)
	}
}

// WithEnricher registers a context-aware Record enricher invoked before
// validation, hashing, and persistence.
func WithEnricher(fn Enricher) ManagerOption {
	return func(m *Manager) {
		if fn != nil {
			m.enrichers = append(m.enrichers, fn)
		}
	}
}

// WithExtensionManager wires a panGOlin domain.ExtensionManager to apply
// defaults and validate Record.Extra under ExtensionEntityType ("audit.record").
func WithExtensionManager(em *domain.ExtensionManager) ManagerOption {
	return func(m *Manager) { m.extensionMgr = em }
}

// WithSensitiveKeys appends project-specific sensitive key names to the
// fail-closed ExtraProperties sensitive-key guard.
func WithSensitiveKeys(keys ...string) ManagerOption {
	return func(m *Manager) {
		if m.extraSensitiveKeys == nil {
			m.extraSensitiveKeys = make(map[string]struct{})
		}
		for _, k := range keys {
			collapsed, _ := normalizeKeyTokens(k)
			if collapsed != "" {
				m.extraSensitiveKeys[collapsed] = struct{}{}
			}
		}
	}
}

// WithExtraRedactor configures an optional redactor for sensitive ExtraProperties
// keys instead of fail-closed rejection.
func WithExtraRedactor(fn ExtraRedactor) ManagerOption {
	return func(m *Manager) { m.extraRedactor = fn }
}

// WithMaxExtraBytes sets the maximum serialized JSON byte size for Record.Extra
// (default 64 KiB).
func WithMaxExtraBytes(n int) ManagerOption {
	return func(m *Manager) {
		if n > 0 {
			m.maxExtraBytes = n
		}
	}
}

// WithWriteHook registers a same-transaction sidecar persistence hook invoked
// after the audit record and indexed attributes are written.
func WithWriteHook(fn WriteHook) ManagerOption {
	return func(m *Manager) {
		if fn != nil {
			m.writeHooks = append(m.writeHooks, fn)
		}
	}
}

// WithEntryHasher overrides the hash-chain digest function used by both Record
// and VerifyChain, enabling seamless integration with pre-existing hash chains.
func WithEntryHasher(fn EntryHasher) ManagerOption {
	return func(m *Manager) { m.entryHasher = fn }
}

// WithGenesisHash overrides the genesis prev_hash expected at seq=1 (including
// empty string "" for legacy chains that start from an empty previous hash).
func WithGenesisHash(genesis string) ManagerOption {
	return func(m *Manager) {
		m.customGenesis = genesis
		m.hasCustomGenesis = true
	}
}

// WithLegacyVerifyHashers registers fallback EntryHashers tried by VerifyChain
// when verifying historical records produced under an earlier hash format.
func WithLegacyVerifyHashers(hashers ...EntryHasher) ManagerOption {
	return func(m *Manager) {
		for _, fn := range hashers {
			if fn != nil {
				m.legacyVerifyHashers = append(m.legacyVerifyHashers, fn)
			}
		}
	}
}

// WithCSVExtraColumns appends named ExtraProperties keys as additional
// formula-sanitized columns in CSV exports.
func WithCSVExtraColumns(keys ...string) ManagerOption {
	return func(m *Manager) {
		m.csvExtraColumns = dedupStrings(append(append([]string{}, m.csvExtraColumns...), keys...))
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
	return clock.Effective(m.Clock).Now().UTC().Truncate(time.Microsecond)
}

func (m *Manager) recordsTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "records")
}
func (m *Manager) headsTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "chain_heads")
}
func (m *Manager) linksTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "chain_links")
}
func (m *Manager) archivesTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "archives")
}
func (m *Manager) attrsTable() string {
	return m.Dialect.Effective().Table("pangolin_audit", "record_attributes")
}

func (m *Manager) effectiveGenesisHash() string {
	if m.hasCustomGenesis {
		return m.customGenesis
	}
	return GenesisHash
}

func (m *Manager) computeEntryHash(seq int64, prevHash string, rec StoredRecord) string {
	if m.entryHasher != nil {
		return m.entryHasher(seq, prevHash, rec)
	}
	return ComputeEntryHash(seq, prevHash, rec)
}

func (m *Manager) matchesEntryHash(seq int64, prevHash string, rec StoredRecord) bool {
	if m.computeEntryHash(seq, prevHash, rec) == rec.EntryHash {
		return true
	}
	for _, fn := range m.legacyVerifyHashers {
		if fn(seq, prevHash, rec) == rec.EntryHash {
			return true
		}
	}
	return false
}

func (m *Manager) extraGuard() extraGuardConfig {
	return extraGuardConfig{
		maxBytes:     m.maxExtraBytes,
		extraBlocked: m.extraSensitiveKeys,
		redactor:     m.extraRedactor,
		extensionMgr: m.extensionMgr,
	}
}

func readOnlyTxOpts(d dbport.Dialect) *sql.TxOptions {
	if d.Effective().Engine == dbport.EngineSQLite {
		return nil
	}
	return &sql.TxOptions{ReadOnly: true}
}

func (m *Manager) setPGRLS(ctx context.Context, tx *sql.Tx, tenantID, scopeKind, scopeID string) error {
	if m.Dialect.Effective().Engine != dbport.EnginePostgres || m.effectiveRLSMode() != dbport.RLSEnforced {
		return nil
	}
	_, err := tx.ExecContext(
		ctx,
		`SELECT set_config('pangolin.tenant_id',$1,true),set_config('app.tenant_id',$1,true),set_config('app.scope_kind',$2,true),set_config('app.scope_id',$3,true)`,
		tenantID, scopeKind, scopeID,
	)
	return err
}

type chainRunner interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowChainRunner struct{ ex dbport.Executor }

func (r uowChainRunner) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := r.ex.Exec(ctx, query, args...)
	return res.RowsAffected, err
}

func (r uowChainRunner) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return r.ex.QueryRowWrite(ctx, query, args...)
}

type txChainRunner struct{ tx *sql.Tx }

func (r txChainRunner) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := r.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (r txChainRunner) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return r.tx.QueryRowContext(ctx, query, args...)
}

type writeExecAdapter struct{ runner chainRunner }

func (w writeExecAdapter) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	return w.runner.exec(ctx, query, args...)
}

// Record persists an audit record and, when HashChainEnabled is true, appends
// it atomically to the tenant's SHA-256 hash chain.
// Enrichers, ExtensionManager defaults/validation, fail-closed sensitive-key
// guards, declared indexed record_attributes, and WriteHooks all participate
// atomically in the active UOW or standalone transaction.
// For SQLite multi-writer serialization, configure the DSN with _txlock=immediate.
func (m *Manager) Record(ctx context.Context, r Record) (StoredRecord, error) {
	if ctx == nil {
		return StoredRecord{}, ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return StoredRecord{}, scope.ErrDenied
	}
	r.Extra = r.Extra.Clone()
	for _, enrich := range m.enrichers {
		if err := enrich(ctx, &r); err != nil {
			return StoredRecord{}, err
		}
	}
	if !valid(r) {
		return StoredRecord{}, ErrInvalid
	}
	attributeCredential(ctx, &r)
	cleanExtra, extraJSON, err := prepareExtraProperties(r.Extra, m.extraGuard())
	if err != nil {
		return StoredRecord{}, err
	}
	r.Extra = cleanExtra

	ex, err := dbport.Current(ctx)
	if err == nil {
		rec := newStoredRecord(b, r, false, "")
		if err := m.insertRecordWithExtra(ctx, uowChainRunner{ex: ex}, &rec, extraJSON, false, "", true); err != nil {
			return StoredRecord{}, err
		}
		return rec, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return StoredRecord{}, err
	}
	return m.recordStandaloneWithExtra(ctx, b, r, extraJSON, false, "", true)
}

func newStoredRecord(b scope.ScopeBinding, r Record, isBoundary bool, boundaryMeta string) StoredRecord {
	return StoredRecord{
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
		Extra:         r.Extra.Clone(),
		IsBoundary:    isBoundary,
		BoundaryMeta:  boundaryMeta,
	}
}

func (m *Manager) recordStandaloneWithBinding(ctx context.Context, b scope.ScopeBinding, r Record, isBoundary bool, boundaryMeta string) (StoredRecord, error) {
	return m.recordStandaloneWithExtra(ctx, b, r, "{}", isBoundary, boundaryMeta, false)
}

func (m *Manager) recordStandaloneWithExtra(ctx context.Context, b scope.ScopeBinding, r Record, extraJSON string, isBoundary bool, boundaryMeta string, runHooks bool) (StoredRecord, error) {
	rec := newStoredRecord(b, r, isBoundary, boundaryMeta)

	//archguard:allow-raw-sql reason=infrastructure-audit-hash-chain-tx
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return StoredRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := m.setPGRLS(ctx, tx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
		return StoredRecord{}, err
	}
	if err := m.insertRecordWithExtra(ctx, txChainRunner{tx: tx}, &rec, extraJSON, isBoundary, boundaryMeta, runHooks); err != nil {
		return StoredRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return StoredRecord{}, err
	}
	return rec, nil
}

func (m *Manager) insertRecord(ctx context.Context, runner chainRunner, rec *StoredRecord, isBoundary bool, boundaryMeta string) error {
	extraJSON := canonicalExtraJSON(rec.Extra)
	if extraJSON == "" {
		extraJSON = "{}"
	}
	return m.insertRecordWithExtra(ctx, runner, rec, extraJSON, isBoundary, boundaryMeta, false)
}

func (m *Manager) insertRecordWithExtra(ctx context.Context, runner chainRunner, rec *StoredRecord, extraJSON string, isBoundary bool, boundaryMeta string, runHooks bool) error {
	d := m.Dialect.Effective()
	rec.IsBoundary = isBoundary
	rec.BoundaryMeta = boundaryMeta

	if !m.HashChainEnabled {
		rec.At = m.now()
		if err := m.insertRecordRow(ctx, runner, d, rec, extraJSON); err != nil {
			return err
		}
		if err := m.insertIndexedAttributes(ctx, runner, d, rec); err != nil {
			return err
		}
		if runHooks {
			return m.runWriteHooks(ctx, runner, *rec)
		}
		return nil
	}

	// Acquire the tenant chain_heads row lock FIRST so:
	//  1. rec.At is computed monotonically (max(now, head.updated_at)) under the lock (prevents out-of-order archival holes),
	//  2. MySQL uses ON DUPLICATE KEY UPDATE to acquire an X-lock directly without S->X upgrade deadlock (Error 1213),
	//  3. PostgreSQL takes FOR UPDATE first on the hot path and only inserts genesis on sql.ErrNoRows.
	now := m.now()
	genesis := m.effectiveGenesisHash()
	var lastSeq int64
	var lastHash string
	var rawUpdatedAt any

	switch d.Engine {
	case dbport.EngineMySQL:
		qUpsert := fmt.Sprintf(
			"INSERT INTO %s (tenant_id, last_seq, last_hash, updated_at) VALUES (%s) ON DUPLICATE KEY UPDATE updated_at = updated_at",
			m.headsTable(), d.Placeholders(1, 4),
		)
		if _, err := runner.exec(ctx, qUpsert, rec.TenantID, int64(0), genesis, dbport.TimestampParam(d, now)); err != nil {
			return err
		}
		qHead := fmt.Sprintf("SELECT last_seq, last_hash, updated_at FROM %s WHERE tenant_id = %s FOR UPDATE", m.headsTable(), d.Placeholder(1))
		if err := runner.queryRow(ctx, qHead, rec.TenantID).Scan(&lastSeq, &lastHash, &rawUpdatedAt); err != nil {
			return err
		}
	case dbport.EngineSQLite:
		initSQL := d.InsertIgnoreSQL(
			m.headsTable(),
			[]string{"tenant_id", "last_seq", "last_hash", "updated_at"},
		)
		if _, err := runner.exec(ctx, initSQL, rec.TenantID, int64(0), genesis, dbport.TimestampParam(d, now)); err != nil {
			return err
		}
		qHead := fmt.Sprintf("SELECT last_seq, last_hash, updated_at FROM %s WHERE tenant_id = %s", m.headsTable(), d.Placeholder(1))
		if err := runner.queryRow(ctx, qHead, rec.TenantID).Scan(&lastSeq, &lastHash, &rawUpdatedAt); err != nil {
			return err
		}
	default:
		qHead := fmt.Sprintf("SELECT last_seq, last_hash, updated_at FROM %s WHERE tenant_id = %s FOR UPDATE", m.headsTable(), d.Placeholder(1))
		err := runner.queryRow(ctx, qHead, rec.TenantID).Scan(&lastSeq, &lastHash, &rawUpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			initSQL := d.InsertIgnoreSQL(
				m.headsTable(),
				[]string{"tenant_id", "last_seq", "last_hash", "updated_at"},
			)
			if _, err := runner.exec(ctx, initSQL, rec.TenantID, int64(0), genesis, dbport.TimestampParam(d, now)); err != nil {
				return err
			}
			err = runner.queryRow(ctx, qHead, rec.TenantID).Scan(&lastSeq, &lastHash, &rawUpdatedAt)
		}
		if err != nil {
			return err
		}
	}

	headUpdatedAt, err := dbport.ParseTimestamp(rawUpdatedAt)
	if err != nil {
		return fmt.Errorf("audit: parse chain_heads.updated_at: %w", err)
	}
	now = m.now()
	if lastSeq > 0 && now.Before(headUpdatedAt) {
		now = headUpdatedAt.UTC().Truncate(time.Microsecond)
	}
	rec.At = now
	rec.Seq = lastSeq + 1
	rec.PrevHash = lastHash
	rec.EntryHash = m.computeEntryHash(rec.Seq, rec.PrevHash, *rec)

	if err := m.insertRecordRow(ctx, runner, d, rec, extraJSON); err != nil {
		return err
	}
	if err := m.insertIndexedAttributes(ctx, runner, d, rec); err != nil {
		return err
	}

	qLink := fmt.Sprintf(
		"INSERT INTO %s (record_id, tenant_id, seq, prev_hash, entry_hash, is_boundary, boundary_meta) VALUES (%s)",
		m.linksTable(), d.Placeholders(1, 7),
	)
	if _, err := runner.exec(ctx, qLink, rec.ID, rec.TenantID, rec.Seq, rec.PrevHash, rec.EntryHash, isBoundary, boundaryMeta); err != nil {
		return err
	}

	qUpdHead := fmt.Sprintf(
		"UPDATE %s SET last_seq = %s, last_hash = %s, updated_at = %s WHERE tenant_id = %s",
		m.headsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := runner.exec(ctx, qUpdHead, rec.Seq, rec.EntryHash, dbport.TimestampParam(d, rec.At), rec.TenantID); err != nil {
		return err
	}
	if runHooks {
		return m.runWriteHooks(ctx, runner, *rec)
	}
	return nil
}

func (m *Manager) insertRecordRow(ctx context.Context, runner chainRunner, d dbport.Dialect, rec *StoredRecord, extraJSON string) error {
	if extraJSON == "" {
		extraJSON = "{}"
	}
	qRec := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, principal_kind, principal_id, action, resource, result, trace, duration_ns, at, extra_properties) VALUES (%s)",
		m.recordsTable(), d.Placeholders(1, 13),
	)
	_, err := runner.exec(ctx, qRec,
		rec.ID, rec.TenantID, rec.ScopeKind, rec.ScopeID,
		rec.PrincipalKind, rec.PrincipalID, rec.Action, rec.Resource,
		rec.Result, rec.Trace, rec.DurationNS, dbport.TimestampParam(d, rec.At),
		extraJSON,
	)
	return err
}

func (m *Manager) insertIndexedAttributes(ctx context.Context, runner chainRunner, d dbport.Dialect, rec *StoredRecord) error {
	attrs := extractIndexedAttributes(rec.Extra, m.indexedProperties)
	if len(attrs) == 0 {
		return nil
	}
	qAttr := fmt.Sprintf(
		"INSERT INTO %s (record_id, tenant_id, attr_key, attr_value) VALUES (%s)",
		m.attrsTable(), d.Placeholders(1, 4),
	)
	for _, kv := range attrs {
		if _, err := runner.exec(ctx, qAttr, rec.ID, rec.TenantID, kv.Key, kv.Value); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) runWriteHooks(ctx context.Context, runner chainRunner, rec StoredRecord) error {
	if len(m.writeHooks) == 0 {
		return nil
	}
	ex := writeExecAdapter{runner: runner}
	for _, hook := range m.writeHooks {
		if err := hook(ctx, ex, rec); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) selfAuditRead(ctx context.Context, b scope.ScopeBinding, action, filterSig string) {
	now := m.now()
	dedupKey := b.Ref.TenantID + "\x1f" + b.Ref.Kind + "\x1f" + b.Ref.ID + "\x1f" +
		b.Principal.Kind + "\x1f" + b.Principal.ID + "\x1f" + action + "\x1f" + filterSig
	if m.SelfAuditDedup > 0 {
		m.dedupMu.Lock()
		if m.dedupSeen == nil {
			m.dedupSeen = make(map[string]time.Time)
		}
		if exp, ok := m.dedupSeen[dedupKey]; ok && now.Before(exp) {
			m.dedupMu.Unlock()
			return
		}
		if len(m.dedupSeen) >= maxSelfAuditDedupEntries/2 {
			for k, exp := range m.dedupSeen {
				if !now.Before(exp) {
					delete(m.dedupSeen, k)
				}
			}
		}
		for len(m.dedupSeen) >= maxSelfAuditDedupEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, exp := range m.dedupSeen {
				if first || exp.Before(oldestExp) {
					oldestKey, oldestExp, first = k, exp, false
				}
			}
			delete(m.dedupSeen, oldestKey)
		}
		m.dedupSeen[dedupKey] = now.Add(m.SelfAuditDedup)
		m.dedupMu.Unlock()
	}
	_, _ = m.recordStandaloneWithBinding(ctx, b, Record{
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
	return m.query(ctx, b, f, true)
}

func (m *Manager) query(ctx context.Context, b scope.ScopeBinding, f QueryFilter, selfAudit bool) (QueryPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := max(0, f.Offset)

	order := f.Order
	if order == "" {
		order = OrderDesc
	}
	if order != OrderDesc && order != OrderAsc {
		return QueryPage{}, fmt.Errorf("%w: invalid order %q", ErrInvalid, f.Order)
	}

	var (
		hasCursor bool
		cursorSeq int64
	)
	if trimmedCursor := strings.TrimSpace(f.Cursor); trimmedCursor != "" {
		if !m.HashChainEnabled || offset > 0 {
			return QueryPage{}, fmt.Errorf("%w: cursor requires hash chain and zero offset", ErrInvalid)
		}
		v, err := strconv.ParseInt(trimmedCursor, 10, 64)
		if err != nil || v <= 0 {
			return QueryPage{}, fmt.Errorf("%w: invalid cursor %q", ErrInvalid, f.Cursor)
		}
		hasCursor = true
		cursorSeq = v
	}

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
	actions := effectiveActionFilter(f.Action, f.Actions)
	if len(actions) == 1 {
		addCond("r.action", "=", actions[0])
	} else if len(actions) > 1 {
		phs := make([]string, len(actions))
		for i, act := range actions {
			phs[i] = d.Placeholder(nextIdx)
			args = append(args, act)
			nextIdx++
		}
		where = append(where, fmt.Sprintf("r.action IN (%s)", strings.Join(phs, ", ")))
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
	attrKeys := sortedAttributeKeys(f.Attributes)
	for _, k := range attrKeys {
		tk := strings.TrimSpace(k)
		tv := strings.TrimSpace(f.Attributes[k])
		if tk == "" || len(tk) > maxAttrKeyLength || tv == "" || len(tv) > maxAttrValueLength {
			return QueryPage{}, fmt.Errorf("%w: invalid attribute filter %q", ErrInvalid, k)
		}
		kPh := d.Placeholder(nextIdx)
		vPh := d.Placeholder(nextIdx + 1)
		where = append(where, fmt.Sprintf(
			"EXISTS (SELECT 1 FROM %s a WHERE a.record_id = r.id AND a.tenant_id = r.tenant_id AND a.attr_key = %s AND a.attr_value = %s)",
			m.attrsTable(), kPh, vPh,
		))
		args = append(args, tk, tv)
		nextIdx += 2
	}
	whereSQL := strings.Join(where, " AND ")

	//archguard:allow-raw-sql reason=infrastructure-audit-query-tx
	tx, err := m.DB.BeginTx(ctx, readOnlyTxOpts(d))
	if err != nil {
		return QueryPage{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := m.setPGRLS(ctx, tx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
		return QueryPage{}, err
	}

	qCount := fmt.Sprintf("SELECT COUNT(*) FROM %s r WHERE %s", m.recordsTable(), whereSQL)
	var total int64
	if err := tx.QueryRowContext(ctx, qCount, args...).Scan(&total); err != nil {
		return QueryPage{}, err
	}

	rowWhere := whereSQL
	rowArgs := append([]any{}, args...)
	rowIdx := nextIdx
	if hasCursor {
		if order == OrderAsc {
			rowWhere += fmt.Sprintf(" AND l.seq > %s", d.Placeholder(rowIdx))
		} else {
			rowWhere += fmt.Sprintf(" AND l.seq < %s", d.Placeholder(rowIdx))
		}
		rowArgs = append(rowArgs, cursorSeq)
		rowIdx++
	}

	fetchLimit := limit
	if m.HashChainEnabled {
		fetchLimit = limit + 1
	}

	var qRows string
	if m.HashChainEnabled {
		orderSQL := "COALESCE(l.seq, 0) DESC, r.at DESC, r.id DESC"
		if order == OrderAsc {
			orderSQL = "COALESCE(l.seq, 0) ASC, r.at ASC, r.id ASC"
		}
		joinType := "LEFT JOIN"
		if hasCursor {
			joinType = "INNER JOIN"
		}
		if hasCursor {
			qRows = fmt.Sprintf(
				"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}'), "+
					"COALESCE(l.seq, 0), COALESCE(l.prev_hash, ''), COALESCE(l.entry_hash, ''), COALESCE(l.is_boundary, %s), COALESCE(l.boundary_meta, '') "+
					"FROM %s r %s %s l ON l.record_id = r.id WHERE %s ORDER BY %s LIMIT %s",
				boolFalseLiteral(d), m.recordsTable(), joinType, m.linksTable(), rowWhere, orderSQL, d.Placeholder(rowIdx),
			)
			rowArgs = append(rowArgs, fetchLimit)
		} else {
			qRows = fmt.Sprintf(
				"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}'), "+
					"COALESCE(l.seq, 0), COALESCE(l.prev_hash, ''), COALESCE(l.entry_hash, ''), COALESCE(l.is_boundary, %s), COALESCE(l.boundary_meta, '') "+
					"FROM %s r %s %s l ON l.record_id = r.id WHERE %s ORDER BY %s LIMIT %s OFFSET %s",
				boolFalseLiteral(d), m.recordsTable(), joinType, m.linksTable(), rowWhere, orderSQL, d.Placeholder(rowIdx), d.Placeholder(rowIdx+1),
			)
			rowArgs = append(rowArgs, fetchLimit, offset)
		}
	} else {
		orderSQL := "r.at DESC, r.id DESC"
		if order == OrderAsc {
			orderSQL = "r.at ASC, r.id ASC"
		}
		qRows = fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}') "+
				"FROM %s r WHERE %s ORDER BY %s LIMIT %s OFFSET %s",
			m.recordsTable(), rowWhere, orderSQL, d.Placeholder(rowIdx), d.Placeholder(rowIdx+1),
		)
		rowArgs = append(rowArgs, fetchLimit, offset)
	}
	rows, err := tx.QueryContext(ctx, qRows, rowArgs...)
	if err != nil {
		return QueryPage{}, err
	}

	records := make([]StoredRecord, 0, fetchLimit)
	for rows.Next() {
		rec, err := scanStoredRecord(rows, m.HashChainEnabled)
		if err != nil {
			_ = rows.Close()
			return QueryPage{}, err
		}
		records = append(records, rec)
	}
	if err := rows.Close(); err != nil {
		return QueryPage{}, err
	}
	if err := rows.Err(); err != nil {
		return QueryPage{}, err
	}
	_ = tx.Rollback()

	var nextCursor string
	if m.HashChainEnabled && len(records) > limit {
		records = records[:limit]
		if last := records[len(records)-1]; last.Seq > 0 {
			nextCursor = strconv.FormatInt(last.Seq, 10)
		}
	}

	if selfAudit {
		// Self-audit the read after query completes (deduplicated within short window).
		filterSig := fmt.Sprintf("%s|%s|%s|%s|%s|%s", strings.Join(actions, ","), f.Resource, f.Result, f.PrincipalID, strings.Join(attrKeys, ","), f.Cursor)
		m.selfAuditRead(ctx, b, "audit.records.read", filterSig)
	}

	return QueryPage{Records: records, Total: total, Limit: limit, Offset: offset, NextCursor: nextCursor}, nil
}

func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	if trimmed := strings.TrimLeft(s, " "); len(trimmed) > 0 {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	return s
}

func formatCSVExtraValue(extra domain.ExtraProperties, key string) string {
	v, ok := extra.Get(key)
	if !ok || v == nil {
		return ""
	}
	if s, ok := formatScalarAttr(v); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Export writes matching audit records as JSONL ("jsonl") or CSV ("csv") to w
// and records a deduplicated self-audit export event.
func (m *Manager) Export(ctx context.Context, f QueryFilter, format string, w io.Writer) (int, error) {
	n, _, err := m.ExportWithCursor(ctx, f, format, w)
	return n, err
}

// ExportWithCursor writes matching audit records as JSONL or CSV to w, returning
// both the exported record count and the next seq keyset cursor (empty when exhausted).
func (m *Manager) ExportWithCursor(ctx context.Context, f QueryFilter, format string, w io.Writer) (int, string, error) {
	if ctx == nil || w == nil || (format != "jsonl" && format != "csv") {
		return 0, "", ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, "", scope.ErrDenied
	}
	if f.Limit <= 0 {
		f.Limit = 500
	}
	page, err := m.query(ctx, b, f, false)
	if err != nil {
		return 0, "", err
	}

	switch format {
	case "jsonl":
		enc := json.NewEncoder(w)
		for _, rec := range page.Records {
			if err := enc.Encode(rec); err != nil {
				return 0, "", err
			}
		}
	case "csv":
		cw := csv.NewWriter(w)
		header := []string{"id", "tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id", "action", "resource", "result", "trace", "duration_ns", "at", "seq", "entry_hash"}
		for _, col := range m.csvExtraColumns {
			header = append(header, sanitizeCSVCell(col))
		}
		if err := cw.Write(header); err != nil {
			return 0, "", err
		}
		for _, rec := range page.Records {
			row := []string{
				sanitizeCSVCell(rec.ID),
				sanitizeCSVCell(rec.TenantID),
				sanitizeCSVCell(rec.ScopeKind),
				sanitizeCSVCell(rec.ScopeID),
				sanitizeCSVCell(rec.PrincipalKind),
				sanitizeCSVCell(rec.PrincipalID),
				sanitizeCSVCell(rec.Action),
				sanitizeCSVCell(rec.Resource),
				sanitizeCSVCell(rec.Result),
				sanitizeCSVCell(rec.Trace),
				sanitizeCSVCell(strconv.FormatInt(rec.DurationNS, 10)),
				sanitizeCSVCell(rec.At.UTC().Format(time.RFC3339Nano)),
				sanitizeCSVCell(strconv.FormatInt(rec.Seq, 10)),
				sanitizeCSVCell(rec.EntryHash),
			}
			for _, col := range m.csvExtraColumns {
				row = append(row, sanitizeCSVCell(formatCSVExtraValue(rec.Extra, col)))
			}
			if err := cw.Write(row); err != nil {
				return 0, "", err
			}
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return 0, "", err
		}
	}
	actions := effectiveActionFilter(f.Action, f.Actions)
	m.selfAuditRead(ctx, b, "audit.records.export", format+"|"+strings.Join(actions, ",")+"|"+f.Resource+"|"+f.Cursor)
	return len(page.Records), page.NextCursor, nil
}

// VerifyChain checks the SHA-256 hash chain for tenantID from the earliest
// remaining link (either seq=1/GENESIS or an archival anchor verified against
// archives) through the chain head, detecting row modification, tail truncation,
// full wipe, unlinked rows, hash mismatch, or sequence gaps.
func (m *Manager) VerifyChain(ctx context.Context, tenantID string) (ChainReport, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return ChainReport{}, ErrInvalid
	}
	d := m.Dialect.Effective()

	// Single read-only transaction ensures snapshot consistency across
	// chain_heads, archives, chain_links, and records, and avoids SQLite
	// MaxOpenConns(1) deadlocks by reading metadata before opening rows.
	//archguard:allow-raw-sql reason=infrastructure-audit-verify-tx
	tx, err := m.DB.BeginTx(ctx, readOnlyTxOpts(d))
	if err != nil {
		return ChainReport{}, err
	}
	defer func() { _ = tx.Rollback() }()

	scopeKind, scopeID := "tenant", tenantID
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == tenantID {
		scopeKind, scopeID = b.Ref.Kind, b.Ref.ID
	}
	if err := m.setPGRLS(ctx, tx, tenantID, scopeKind, scopeID); err != nil {
		return ChainReport{}, err
	}

	var hasHead bool
	var headLastSeq int64
	var headLastHash string
	qHead := fmt.Sprintf("SELECT last_seq, last_hash FROM %s WHERE tenant_id = %s", m.headsTable(), d.Placeholder(1))
	if err := tx.QueryRowContext(ctx, qHead, tenantID).Scan(&headLastSeq, &headLastHash); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return ChainReport{}, err
		}
	} else {
		hasHead = true
	}

	var hasArchive bool
	var archivedID string
	var archivedLastSeq int64
	var archivedLastHash string
	qArch := fmt.Sprintf(
		"SELECT id, last_seq, last_hash FROM %s WHERE tenant_id = %s ORDER BY last_seq DESC LIMIT 1",
		m.archivesTable(), d.Placeholder(1),
	)
	if err := tx.QueryRowContext(ctx, qArch, tenantID).Scan(&archivedID, &archivedLastSeq, &archivedLastHash); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return ChainReport{}, err
		}
	} else {
		hasArchive = true
	}

	q := fmt.Sprintf(
		"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}'), "+
			"l.seq, l.prev_hash, l.entry_hash, l.is_boundary, l.boundary_meta "+
			"FROM %s l INNER JOIN %s r ON r.id = l.record_id WHERE l.tenant_id = %s ORDER BY l.seq ASC",
		m.linksTable(), m.recordsTable(), d.Placeholder(1),
	)
	rows, err := tx.QueryContext(ctx, q, tenantID)
	if err != nil {
		return ChainReport{}, err
	}

	rep := ChainReport{TenantID: tenantID, Valid: true}
	if hasArchive {
		rep.ArchivedThroughSeq = archivedLastSeq
		rep.ArchivedArchiveID = archivedID
	}
	var expectedSeq int64
	var expectedPrev string
	var firstAt time.Time
	first := true

	for rows.Next() {
		rec, err := scanStoredRecord(rows, true)
		if err != nil {
			_ = rows.Close()
			return ChainReport{}, err
		}
		if first {
			first = false
			rep.FirstSeq = rec.Seq
			firstAt = rec.At
			if rec.Seq == 1 {
				expectedSeq = 1
				expectedPrev = m.effectiveGenesisHash()
			} else if hasArchive && archivedLastSeq > 0 && archivedLastHash != "" && rec.Seq == archivedLastSeq+1 && rec.PrevHash == archivedLastHash {
				expectedSeq = archivedLastSeq + 1
				expectedPrev = archivedLastHash
			} else {
				rep.Valid = false
				rep.BrokenAtSeq = rec.Seq
				if hasArchive && archivedLastSeq > 0 {
					if rec.Seq != archivedLastSeq+1 {
						rep.Reason = fmt.Sprintf("sequence gap after archive: expected %d, got %d", archivedLastSeq+1, rec.Seq)
					} else if archivedLastHash == "" {
						rep.Reason = "archive anchor missing last_hash"
					} else {
						rep.Reason = "prev_hash mismatch against archive anchor"
					}
				} else {
					rep.Reason = fmt.Sprintf("sequence gap: expected 1, got %d", rec.Seq)
				}
				_ = rows.Close()
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
		}
		if rec.Seq != expectedSeq {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = fmt.Sprintf("sequence gap: expected %d, got %d", expectedSeq, rec.Seq)
			_ = rows.Close()
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		if rec.PrevHash != expectedPrev {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = "prev_hash mismatch"
			_ = rows.Close()
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		if !m.matchesEntryHash(rec.Seq, rec.PrevHash, rec) {
			rep.Valid = false
			rep.BrokenAtSeq = rec.Seq
			rep.Reason = "entry_hash tamper detected"
			_ = rows.Close()
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		rep.VerifiedCount++
		rep.LastSeq = rec.Seq
		rep.LastHash = rec.EntryHash
		expectedSeq = rec.Seq + 1
		expectedPrev = rec.EntryHash
	}
	if err := rows.Close(); err != nil {
		return ChainReport{}, err
	}
	if err := rows.Err(); err != nil {
		return ChainReport{}, err
	}

	// Verify chain head integrity (catches tail truncation, full wipe, or head tampering).
	if hasHead && headLastSeq > 0 {
		if rep.VerifiedCount == 0 {
			rep.Valid = false
			rep.BrokenAtSeq = headLastSeq
			rep.Reason = fmt.Sprintf("chain links missing for head seq %d", headLastSeq)
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		if rep.LastSeq != headLastSeq || rep.LastHash != headLastHash {
			rep.Valid = false
			rep.BrokenAtSeq = headLastSeq
			rep.Reason = fmt.Sprintf("chain head mismatch: expected seq %d, verified %d", headLastSeq, rep.LastSeq)
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
	} else if rep.VerifiedCount > 0 {
		rep.Valid = false
		rep.BrokenAtSeq = rep.LastSeq
		rep.Reason = "chain head missing or reset"
		return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
	}

	// Detect unlinked rows in records (forged rows or deleted chain_links).
	var unlinked int64
	if rep.VerifiedCount == 0 {
		qUnlinked := fmt.Sprintf(
			"SELECT COUNT(*) FROM %s r LEFT JOIN %s l ON l.record_id = r.id WHERE r.tenant_id = %s AND l.record_id IS NULL",
			m.recordsTable(), m.linksTable(), d.Placeholder(1),
		)
		if err := tx.QueryRowContext(ctx, qUnlinked, tenantID).Scan(&unlinked); err != nil {
			return ChainReport{}, err
		}
	} else {
		qUnlinked := fmt.Sprintf(
			"SELECT COUNT(*) FROM %s r LEFT JOIN %s l ON l.record_id = r.id WHERE r.tenant_id = %s AND l.record_id IS NULL AND r.at >= %s",
			m.recordsTable(), m.linksTable(), d.Placeholder(1), d.Placeholder(2),
		)
		if err := tx.QueryRowContext(ctx, qUnlinked, tenantID, dbport.TimestampParam(d, firstAt)).Scan(&unlinked); err != nil {
			return ChainReport{}, err
		}
	}
	if unlinked > 0 {
		rep.Valid = false
		rep.Reason = fmt.Sprintf("unlinked audit records detected: %d", unlinked)
		return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
	}

	return rep, nil
}

// ArchiveBefore exports a strict contiguous prefix of records for tenantID
// older than cutoff to sink, reads back and verifies every row checksum against
// the database snapshot, then atomically locks chain_heads, verifies no
// overlapping archival occurred, deletes archived rows, writes a chained
// boundary event, and records the archive receipt including last_hash.
func (m *Manager) ArchiveBefore(ctx context.Context, tenantID string, cutoff time.Time, sink ArchiveSink) (ArchiveResult, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" || sink == nil {
		return ArchiveResult{}, ErrInvalid
	}
	d := m.Dialect.Effective()
	cutoffUTC := cutoff.UTC()
	tsCut := dbport.TimestampParam(d, cutoffUTC)

	// 0. Snapshot candidate batch inside a read-only tx (with PG RLS GUCs).
	//archguard:allow-raw-sql reason=infrastructure-audit-archive-read-tx
	readTx, err := m.DB.BeginTx(ctx, readOnlyTxOpts(d))
	if err != nil {
		return ArchiveResult{}, err
	}
	if err := m.setPGRLS(ctx, readTx, tenantID, "tenant", tenantID); err != nil {
		_ = readTx.Rollback()
		return ArchiveResult{}, err
	}

	var rows *sql.Rows
	if m.HashChainEnabled {
		q := fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}'), "+
				"l.seq, l.prev_hash, l.entry_hash, l.is_boundary, l.boundary_meta "+
				"FROM %s l INNER JOIN %s r ON r.id = l.record_id WHERE l.tenant_id = %s ORDER BY l.seq ASC",
			m.linksTable(), m.recordsTable(), d.Placeholder(1),
		)
		rows, err = readTx.QueryContext(ctx, q, tenantID)
	} else {
		q := fmt.Sprintf(
			"SELECT r.id, r.tenant_id, r.scope_kind, r.scope_id, r.principal_kind, r.principal_id, r.action, r.resource, r.result, r.trace, r.duration_ns, r.at, COALESCE(r.extra_properties, '{}') "+
				"FROM %s r WHERE r.tenant_id = %s AND r.at < %s ORDER BY r.at ASC, r.id ASC",
			m.recordsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		rows, err = readTx.QueryContext(ctx, q, tenantID, tsCut)
	}
	if err != nil {
		_ = readTx.Rollback()
		return ArchiveResult{}, err
	}

	var batch []StoredRecord
	for rows.Next() {
		rec, err := scanStoredRecord(rows, m.HashChainEnabled)
		if err != nil {
			_ = rows.Close()
			_ = readTx.Rollback()
			return ArchiveResult{}, err
		}
		if m.HashChainEnabled && !rec.At.Before(cutoffUTC) {
			// Strict contiguous prefix: stop at the first chained record at/after cutoff.
			break
		}
		batch = append(batch, rec)
	}
	closeErr := rows.Close()
	rowsErr := rows.Err()
	_ = readTx.Rollback()
	if closeErr != nil {
		return ArchiveResult{}, closeErr
	}
	if rowsErr != nil {
		return ArchiveResult{}, rowsErr
	}
	if len(batch) == 0 {
		return ArchiveResult{Cutoff: cutoffUTC}, nil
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

	// 3. Same-transaction lock + overlap check + tenant-scoped delete + boundary anchor + archive receipt.
	//archguard:allow-raw-sql reason=infrastructure-audit-archive-tx
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return ArchiveResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := m.setPGRLS(ctx, tx, tenantID, "tenant", tenantID); err != nil {
		return ArchiveResult{}, err
	}

	if m.HashChainEnabled {
		// Lock chain_heads FIRST (matching insertRecord lock order) to serialize
		// concurrent archivers and writers without deadlocks.
		if d.Engine == dbport.EngineSQLite {
			qLock := fmt.Sprintf("UPDATE %s SET last_seq = last_seq WHERE tenant_id = %s", m.headsTable(), d.Placeholder(1))
			if _, err := tx.ExecContext(ctx, qLock, tenantID); err != nil {
				return ArchiveResult{}, err
			}
		} else {
			qLock := fmt.Sprintf("SELECT last_seq FROM %s WHERE tenant_id = %s FOR UPDATE", m.headsTable(), d.Placeholder(1))
			var lockedSeq int64
			if err := tx.QueryRowContext(ctx, qLock, tenantID).Scan(&lockedSeq); err != nil {
				return ArchiveResult{}, err
			}
		}

		var existingArchivedSeq int64
		qPrevArch := fmt.Sprintf("SELECT COALESCE(MAX(last_seq), 0) FROM %s WHERE tenant_id = %s", m.archivesTable(), d.Placeholder(1))
		if err := tx.QueryRowContext(ctx, qPrevArch, tenantID).Scan(&existingArchivedSeq); err != nil {
			return ArchiveResult{}, err
		}
		if existingArchivedSeq >= batch[0].Seq || (existingArchivedSeq > 0 && batch[0].Seq != existingArchivedSeq+1) || (existingArchivedSeq == 0 && batch[0].Seq != 1) {
			return ArchiveResult{}, fmt.Errorf(
				"%w: overlapping or stale archive prefix (archived through %d, batch starts at %d)",
				ErrArchiveVerifyFailed, existingArchivedSeq, batch[0].Seq,
			)
		}
	}

	for _, rec := range batch {
		qDelAttrs := fmt.Sprintf("DELETE FROM %s WHERE record_id = %s AND tenant_id = %s", m.attrsTable(), d.Placeholder(1), d.Placeholder(2))
		if _, err := tx.ExecContext(ctx, qDelAttrs, rec.ID, tenantID); err != nil {
			return ArchiveResult{}, err
		}
		if m.HashChainEnabled {
			qDelLink := fmt.Sprintf("DELETE FROM %s WHERE record_id = %s AND tenant_id = %s", m.linksTable(), d.Placeholder(1), d.Placeholder(2))
			res, err := tx.ExecContext(ctx, qDelLink, rec.ID, tenantID)
			if err != nil {
				return ArchiveResult{}, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return ArchiveResult{}, err
			}
			if n != 1 {
				return ArchiveResult{}, fmt.Errorf("%w: link %s already modified (rows=%d)", ErrArchiveVerifyFailed, rec.ID, n)
			}
		}
		qDelRec := fmt.Sprintf("DELETE FROM %s WHERE id = %s AND tenant_id = %s", m.recordsTable(), d.Placeholder(1), d.Placeholder(2))
		res, err := tx.ExecContext(ctx, qDelRec, rec.ID, tenantID)
		if err != nil {
			return ArchiveResult{}, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ArchiveResult{}, err
		}
		if n != 1 {
			return ArchiveResult{}, fmt.Errorf("%w: record %s already modified (rows=%d)", ErrArchiveVerifyFailed, rec.ID, n)
		}
	}

	lastHash := ""
	if m.HashChainEnabled {
		lastHash = batch[len(batch)-1].EntryHash
	}

	metaJSON, _ := json.Marshal(map[string]any{
		"archive_id":     archiveID,
		"archived_count": len(batch),
		"first_seq":      batch[0].Seq,
		"last_seq":       batch[len(batch)-1].Seq,
		"last_hash":      lastHash,
		"archive_sha256": expectedHex,
	})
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
		IsBoundary:    true,
		BoundaryMeta:  string(metaJSON),
	}
	if err := m.insertRecord(ctx, txChainRunner{tx: tx}, &boundaryRec, true, string(metaJSON)); err != nil {
		return ArchiveResult{}, err
	}

	qArch := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, first_seq, last_seq, last_hash, record_count, archive_sha256, cutoff_at, archived_at) VALUES (%s)",
		m.archivesTable(), d.Placeholders(1, 9),
	)
	if _, err := tx.ExecContext(ctx, qArch,
		archiveID, tenantID, batch[0].Seq, batch[len(batch)-1].Seq, lastHash, int64(len(batch)),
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
		Cutoff:         cutoffUTC,
	}, nil
}

// PreviewArchiveBefore performs a read-only dry-run returning the exact number
// of audit records for tenantID that ArchiveBefore would export and delete for
// cutoff (strict contiguous prefix when HashChainEnabled is true).
func (m *Manager) PreviewArchiveBefore(ctx context.Context, tenantID string, cutoff time.Time) (int64, error) {
	if m == nil || m.DB == nil || ctx == nil || strings.TrimSpace(tenantID) == "" {
		return 0, ErrInvalid
	}
	d := m.Dialect.Effective()
	cutoffUTC := cutoff.UTC()
	tsCut := dbport.TimestampParam(d, cutoffUTC)

	//archguard:allow-raw-sql reason=infrastructure-audit-archive-preview-tx
	tx, err := m.DB.BeginTx(ctx, readOnlyTxOpts(d))
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	scopeKind, scopeID := "tenant", tenantID
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == tenantID {
		scopeKind, scopeID = b.Ref.Kind, b.Ref.ID
	}
	if err := m.setPGRLS(ctx, tx, tenantID, scopeKind, scopeID); err != nil {
		return 0, err
	}

	if !m.HashChainEnabled {
		var count int64
		q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND at < %s", m.recordsTable(), d.Placeholder(1), d.Placeholder(2))
		if err := tx.QueryRowContext(ctx, q, tenantID, tsCut).Scan(&count); err != nil {
			return 0, err
		}
		return count, nil
	}

	q := fmt.Sprintf(
		"SELECT r.at FROM %s l INNER JOIN %s r ON r.id = l.record_id WHERE l.tenant_id = %s ORDER BY l.seq ASC",
		m.linksTable(), m.recordsTable(), d.Placeholder(1),
	)
	rows, err := tx.QueryContext(ctx, q, tenantID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var count int64
	for rows.Next() {
		var rawAt any
		if err := rows.Scan(&rawAt); err != nil {
			return 0, err
		}
		at, err := dbport.ParseTimestamp(rawAt)
		if err != nil {
			return 0, fmt.Errorf("audit: parse timestamp: %w", err)
		}
		if !at.UTC().Before(cutoffUTC) {
			break
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

type archiveReceiptRow struct {
	ID            string
	FirstSeq      int64
	LastSeq       int64
	LastHash      string
	RecordCount   int64
	ArchiveSHA256 string
}

// VerifyArchiveChain verifies one or more archived JSONL audit bundles from
// sink end-to-end from seq=1 / genesis across archive boundaries.
//
// When m.DB is non-nil:
//   - If archiveIDs is empty, the ordered archive IDs recorded in the archives
//     table for tenantID are loaded automatically.
//   - Each archive's SHA-256 digest, sequence range, row count, and last_hash
//     are checked against its DB receipt when present.
//   - Continuity into the earliest remaining live chain link (if any) is
//     verified (live.seq == lastArchivedSeq+1 && live.prev_hash == lastHash).
//
// When m.DB is nil, archiveIDs must be provided explicitly and verification
// runs purely offline against sink using m's configured entry hashers and
// genesis hash.
func (m *Manager) VerifyArchiveChain(ctx context.Context, tenantID string, sink ArchiveSink, archiveIDs []string) (ArchiveChainReport, error) {
	if m == nil || ctx == nil || strings.TrimSpace(tenantID) == "" || sink == nil {
		return ArchiveChainReport{}, ErrInvalid
	}
	if m.DB == nil && len(archiveIDs) == 0 {
		return ArchiveChainReport{}, ErrInvalid
	}

	receipts := map[string]archiveReceiptRow{}
	var hasLive bool
	var liveFirstSeq int64
	var liveFirstPrev string

	if m.DB != nil {
		d := m.Dialect.Effective()
		//archguard:allow-raw-sql reason=infrastructure-audit-archive-verify-tx
		tx, err := m.DB.BeginTx(ctx, readOnlyTxOpts(d))
		if err != nil {
			return ArchiveChainReport{}, err
		}
		defer func() { _ = tx.Rollback() }()

		scopeKind, scopeID := "tenant", tenantID
		if b, ok := scope.Current(ctx); ok && b.Ref.TenantID == tenantID {
			scopeKind, scopeID = b.Ref.Kind, b.Ref.ID
		}
		if err := m.setPGRLS(ctx, tx, tenantID, scopeKind, scopeID); err != nil {
			return ArchiveChainReport{}, err
		}

		qArch := fmt.Sprintf(
			"SELECT id, first_seq, last_seq, last_hash, record_count, archive_sha256 FROM %s WHERE tenant_id = %s ORDER BY first_seq ASC, last_seq ASC",
			m.archivesTable(), d.Placeholder(1),
		)
		rows, err := tx.QueryContext(ctx, qArch, tenantID)
		if err != nil {
			return ArchiveChainReport{}, err
		}
		var dbOrder []string
		for rows.Next() {
			var r archiveReceiptRow
			if err := rows.Scan(&r.ID, &r.FirstSeq, &r.LastSeq, &r.LastHash, &r.RecordCount, &r.ArchiveSHA256); err != nil {
				_ = rows.Close()
				return ArchiveChainReport{}, err
			}
			receipts[r.ID] = r
			dbOrder = append(dbOrder, r.ID)
		}
		if err := rows.Close(); err != nil {
			return ArchiveChainReport{}, err
		}
		if err := rows.Err(); err != nil {
			return ArchiveChainReport{}, err
		}
		if len(archiveIDs) == 0 {
			archiveIDs = dbOrder
		}

		qLive := fmt.Sprintf(
			"SELECT seq, prev_hash FROM %s WHERE tenant_id = %s ORDER BY seq ASC LIMIT 1",
			m.linksTable(), d.Placeholder(1),
		)
		if err := tx.QueryRowContext(ctx, qLive, tenantID).Scan(&liveFirstSeq, &liveFirstPrev); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return ArchiveChainReport{}, err
			}
		} else {
			hasLive = true
		}
	}

	rep := ArchiveChainReport{TenantID: tenantID, Valid: true}
	if len(archiveIDs) == 0 {
		if hasLive {
			rep.LiveFirstSeq = liveFirstSeq
			if liveFirstSeq != 1 || liveFirstPrev != m.effectiveGenesisHash() {
				rep.Valid = false
				rep.BrokenAtSeq = liveFirstSeq
				rep.Reason = fmt.Sprintf("live chain starts at seq %d without preceding archive", liveFirstSeq)
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			rep.LinkedToLive = true
		}
		return rep, nil
	}

	expectedSeq := int64(1)
	expectedPrev := m.effectiveGenesisHash()

	for _, rawID := range archiveIDs {
		archiveID := strings.TrimSpace(rawID)
		if archiveID == "" {
			return ArchiveChainReport{}, ErrInvalid
		}
		raw, err := sink.Read(ctx, archiveID)
		if err != nil {
			rep.Valid = false
			rep.BrokenArchiveID = archiveID
			rep.Reason = "failed to read archive from sink"
			return rep, errors.Join(ErrArchiveVerifyFailed, err)
		}
		receipt, hasReceipt := receipts[archiveID]
		if hasReceipt && receipt.ArchiveSHA256 != "" {
			sum := sha256.Sum256(raw)
			if hex.EncodeToString(sum[:]) != receipt.ArchiveSHA256 {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = expectedSeq
				rep.Reason = "archive sha256 mismatch against receipt"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
		}

		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		var fileCount int64
		var fileFirstSeq, fileLastSeq int64
		var fileLastHash string
		for scanner.Scan() {
			var rec StoredRecord
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = expectedSeq
				rep.Reason = "malformed archive JSONL row"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			if rec.TenantID != tenantID {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = rec.Seq
				rep.Reason = "archive record tenant_id mismatch"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			if rec.Seq != expectedSeq {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = rec.Seq
				rep.Reason = fmt.Sprintf("sequence gap in archive %s: expected %d, got %d", archiveID, expectedSeq, rec.Seq)
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			if rec.PrevHash != expectedPrev {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = rec.Seq
				rep.Reason = "prev_hash mismatch in archive"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			if !m.matchesEntryHash(rec.Seq, rec.PrevHash, rec) {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = rec.Seq
				rep.Reason = "entry_hash tamper detected in archive"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
			if fileCount == 0 {
				fileFirstSeq = rec.Seq
			}
			if rep.VerifiedCount == 0 {
				rep.FirstSeq = rec.Seq
			}
			fileCount++
			fileLastSeq = rec.Seq
			fileLastHash = rec.EntryHash
			rep.VerifiedCount++
			rep.LastSeq = rec.Seq
			rep.LastHash = rec.EntryHash
			expectedSeq = rec.Seq + 1
			expectedPrev = rec.EntryHash
		}
		if err := scanner.Err(); err != nil {
			rep.Valid = false
			rep.BrokenArchiveID = archiveID
			rep.Reason = "failed to scan archive JSONL"
			return rep, errors.Join(ErrArchiveVerifyFailed, err)
		}
		if fileCount == 0 {
			rep.Valid = false
			rep.BrokenArchiveID = archiveID
			rep.BrokenAtSeq = expectedSeq
			rep.Reason = "empty archive bundle"
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		if hasReceipt {
			if fileFirstSeq != receipt.FirstSeq || fileLastSeq != receipt.LastSeq || fileCount != receipt.RecordCount || (receipt.LastHash != "" && fileLastHash != receipt.LastHash) {
				rep.Valid = false
				rep.BrokenArchiveID = archiveID
				rep.BrokenAtSeq = fileLastSeq
				rep.Reason = "archive bounds mismatch against receipt"
				return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
			}
		}
		rep.ArchiveCount++
	}

	if hasLive {
		rep.LiveFirstSeq = liveFirstSeq
		if liveFirstSeq != expectedSeq || liveFirstPrev != expectedPrev {
			rep.Valid = false
			rep.BrokenAtSeq = liveFirstSeq
			rep.Reason = fmt.Sprintf("live chain seam mismatch: expected seq %d, got %d", expectedSeq, liveFirstSeq)
			return rep, fmt.Errorf("%w: %s", ErrTampered, rep.Reason)
		}
		rep.LinkedToLive = true
	}

	return rep, nil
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
	var rawExtra string
	if withChain {
		var rawBoundary any
		if err := rows.Scan(
			&rec.ID, &rec.TenantID, &rec.ScopeKind, &rec.ScopeID,
			&rec.PrincipalKind, &rec.PrincipalID, &rec.Action, &rec.Resource,
			&rec.Result, &rec.Trace, &rec.DurationNS, &rawAt, &rawExtra,
			&rec.Seq, &rec.PrevHash, &rec.EntryHash, &rawBoundary, &rec.BoundaryMeta,
		); err != nil {
			return StoredRecord{}, err
		}
		b, err := dbport.ParseBool(rawBoundary)
		if err != nil {
			return StoredRecord{}, fmt.Errorf("audit: parse is_boundary: %w", err)
		}
		rec.IsBoundary = b
	} else {
		if err := rows.Scan(
			&rec.ID, &rec.TenantID, &rec.ScopeKind, &rec.ScopeID,
			&rec.PrincipalKind, &rec.PrincipalID, &rec.Action, &rec.Resource,
			&rec.Result, &rec.Trace, &rec.DurationNS, &rawAt, &rawExtra,
		); err != nil {
			return StoredRecord{}, err
		}
	}
	if trimmed := strings.TrimSpace(rawExtra); trimmed != "" && trimmed != "{}" {
		if err := rec.Extra.UnmarshalJSON([]byte(trimmed)); err != nil {
			return StoredRecord{}, fmt.Errorf("audit: parse extra_properties: %w", err)
		}
	}
	t, err := dbport.ParseTimestamp(rawAt)
	if err != nil {
		return StoredRecord{}, fmt.Errorf("audit: parse timestamp: %w", err)
	}
	rec.At = t.UTC()
	return rec, nil
}
