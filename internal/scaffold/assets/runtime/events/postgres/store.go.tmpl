package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/persistence/database"
	persistence "github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations/*.sql
var Migrations embed.FS

type Store struct {
	pool     *pgxpool.Pool
	policy   outbox.Policy
	capacity Capacity
	clock    clock.Clock
	rlsMode  database.RLSMode
}

// StoreOption customizes PostgreSQL event Store construction.
type StoreOption func(*Store)

// WithRLSMode configures whether PostgreSQL inbox Retry executes set_config.
func WithRLSMode(mode database.RLSMode) StoreOption {
	return func(s *Store) {
		s.rlsMode = mode
	}
}

// WithClock injects a deterministic Clock for PostgreSQL outbox/inbox timestamps.
func WithClock(c clock.Clock) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.clock = c
		}
	}
}

func NewStore(pool *pgxpool.Pool, policy outbox.Policy, opts ...StoreOption) (*Store, error) {
	if pool == nil {
		return nil, outbox.ErrUnavailable
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	s := &Store{pool: pool, policy: policy}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.clock).Now().UTC() }
func (s *Store) Append(ctx context.Context, e distributed.Envelope, raw []byte) error {
	encoded, encodeErr := distributed.Encode(e)
	if encodeErr != nil || !bytes.Equal(encoded, raw) {
		return errors.Join(inbox.ErrContentConflict, encodeErr)
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != (scope.ScopeRef{TenantID: e.TenantID, Kind: e.ScopeKind, ID: e.ScopeID}) {
		return scope.ErrDenied
	}
	ex, err := persistence.Current(ctx, true)
	if err != nil {
		return err
	}
	now := s.now()
	if s.capacity.Outbox > 0 {
		// The configured capacity is sent twice: as the literal GUC value for
		// the trigger's config check and as the integer argument to it.
		_, err = ex.Exec(ctx, `WITH cfg AS (SELECT set_config('`+gucOutboxCapacity+`','`+strconv.Itoa(s.capacity.Outbox)+`',true),pangolin_events.check_capacity_config('outbox',$6)) INSERT INTO pangolin_events.outbox(event_id,tenant_id,scope_kind,scope_id,envelope,next_attempt_at,created_at) SELECT $1,$2,$3,$4,$5,$7::timestamptz,$7::timestamptz FROM cfg`, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, s.capacity.Outbox, now)
	} else {
		_, err = ex.Exec(ctx, `INSERT INTO pangolin_events.outbox(event_id,tenant_id,scope_kind,scope_id,envelope,next_attempt_at,created_at) VALUES($1,$2,$3,$4,$5,$6,$6)`, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, now)
	}
	if err != nil {
		return capacityOf(err)
	}
	return nil
}
func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}
func (s *Store) Claim(ctx context.Context, worker string, p outbox.Policy) (*outbox.Claim, error) {
	if worker == "" || p.Validate() != nil || p != s.policy {
		return nil, outbox.ErrUnavailable
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	now := s.now()
	dead, err := tx.Exec(ctx, `UPDATE pangolin_events.outbox SET state='dead',lease_token=NULL,locked_until=NULL,last_error='MAX_ATTEMPTS' WHERE attempts >= $1 AND ((state='processing' AND locked_until<=$2) OR state='pending')`, p.MaxAttempts, now)
	if err != nil {
		return nil, err
	}
	if dead.RowsAffected() > 0 {
		slog.ErrorContext(ctx, "outbox exhausted delivery attempts", "dead_count", dead.RowsAffected())
	}
	token := rand.Text()
	var raw []byte
	var attempt int
	err = tx.QueryRow(ctx, `UPDATE pangolin_events.outbox SET state='processing',lease_token=$1,locked_by=$2,locked_until=$3,attempts=attempts+1
 WHERE event_id=(SELECT event_id FROM pangolin_events.outbox WHERE attempts < $4 AND ((state='pending' AND next_attempt_at<=$5) OR (state='processing' AND locked_until<=$5)) ORDER BY created_at,event_id FOR UPDATE SKIP LOCKED LIMIT 1)
 AND attempts < $4
 RETURNING envelope,attempts`, token, worker, now.Add(p.Lease), p.MaxAttempts, now).Scan(&raw, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	e, err := distributed.Decode(raw)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &outbox.Claim{Envelope: e, Token: token, Attempts: attempt}, nil
}
func (s *Store) Complete(ctx context.Context, c outbox.Claim, success bool, delay time.Duration, code string) error {
	state := "pending"
	if success {
		state = "sent"
	} else if c.Attempts >= s.policy.MaxAttempts {
		state = "dead"
	}
	now := s.now()
	var sentAt any
	if success {
		sentAt = now
	}
	tag, err := s.pool.Exec(ctx, `UPDATE pangolin_events.outbox SET state=$3,last_error=$4,next_attempt_at=$5::timestamptz,lease_token=NULL,locked_until=NULL,sent_at=$6::timestamptz
 WHERE event_id=$1 AND lease_token=$2 AND state='processing'`, c.Envelope.ID, c.Token, state, code, now.Add(delay), sentAt)
	if err == nil && tag.RowsAffected() != 1 {
		return outbox.ErrLeaseLost
	}
	return err
}
func (s *Store) Persist(ctx context.Context, group string, e distributed.Envelope, raw []byte, producer string) error {
	if group == "" || producer == "" || producer != e.Producer {
		return scope.ErrDenied
	}
	encoded, encodeErr := distributed.Encode(e)
	if encodeErr != nil || !bytes.Equal(encoded, raw) {
		return errors.Join(inbox.ErrContentConflict, encodeErr)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	hash := sha256.Sum256(raw)
	var tag pgconn.CommandTag
	now := s.now()
	if s.capacity.Inbox > 0 {
		tag, err = tx.Exec(ctx, `WITH cfg AS (SELECT set_config('`+gucInboxCapacity+`','`+strconv.Itoa(s.capacity.Inbox)+`',true),pangolin_events.check_capacity_config('inbox',$9)) INSERT INTO pangolin_events.inbox(consumer_group,event_id,tenant_id,scope_kind,scope_id,envelope,fingerprint,verified_producer,next_attempt_at,created_at) SELECT $1,$2,$3,$4,$5,$6,$7,$8,$10::timestamptz,$10::timestamptz FROM cfg ON CONFLICT(consumer_group,event_id) DO NOTHING`, group, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, hash[:], producer, s.capacity.Inbox, now)
	} else {
		tag, err = tx.Exec(ctx, `INSERT INTO pangolin_events.inbox(consumer_group,event_id,tenant_id,scope_kind,scope_id,envelope,fingerprint,verified_producer,next_attempt_at,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$9) ON CONFLICT(consumer_group,event_id) DO NOTHING`, group, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, raw, hash[:], producer, now)
	}
	if err != nil {
		return capacityOf(err)
	}
	var stored, storedHash []byte
	var trusted string
	err = tx.QueryRow(ctx, `SELECT envelope,fingerprint,verified_producer FROM pangolin_events.inbox WHERE consumer_group=$1 AND event_id=$2`, group, e.ID).Scan(&stored, &storedHash, &trusted)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, stored) || !bytes.Equal(hash[:], storedHash) || producer != trusted {
		return inbox.ErrContentConflict
	}
	if tag.RowsAffected() == 0 {
		observability.Record(ctx, "inbox_duplicate")
	}
	return tx.Commit(ctx)
}
func (s *Store) Candidate(ctx context.Context, group string) (*inbox.Candidate, error) {
	list, err := s.Candidates(ctx, group, 1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	c := list[0]
	return &c, nil
}
func (s *Store) Candidates(ctx context.Context, group string, limit int) ([]inbox.Candidate, error) {
	if limit <= 0 {
		limit = 1
	}
	rows, err := s.pool.Query(ctx, `SELECT event_id,envelope,verified_producer,version,fingerprint FROM pangolin_events.inbox WHERE consumer_group=$1 AND state='pending' AND next_attempt_at<=$3 ORDER BY created_at,event_id LIMIT $2`, group, limit, s.now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []inbox.Candidate
	for rows.Next() {
		c := inbox.Candidate{Group: group}
		var raw []byte
		if err := rows.Scan(&c.ID, &raw, &c.Producer, &c.Version, &c.Fingerprint); err != nil {
			return nil, err
		}
		c.Envelope, err = distributed.Decode(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
func (s *Store) Lock(ctx context.Context, c inbox.Candidate) (bool, error) {
	ex, err := persistence.Current(ctx, true)
	if err != nil {
		return false, err
	}
	e := c.Envelope
	var raw, hash []byte
	var producer string
	err = ex.QueryRow(ctx, `SELECT envelope,fingerprint,verified_producer FROM pangolin_events.inbox WHERE consumer_group=$1 AND event_id=$2 AND tenant_id=$3 AND scope_kind=$4 AND scope_id=$5 AND state='pending' AND version=$6 AND next_attempt_at<=$7 FOR UPDATE SKIP LOCKED`, c.Group, c.ID, e.TenantID, e.ScopeKind, e.ScopeID, c.Version, s.now()).Scan(&raw, &hash, &producer)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	encoded, err := distributed.Encode(e)
	if err != nil {
		return false, err
	}
	actualHash := sha256.Sum256(raw)
	if !bytes.Equal(raw, encoded) || !bytes.Equal(hash, actualHash[:]) || !bytes.Equal(hash, c.Fingerprint) || producer != c.Producer {
		return false, inbox.ErrContentConflict
	}
	return true, nil
}
func (s *Store) Processed(ctx context.Context, c inbox.Candidate) error {
	ex, err := persistence.Current(ctx, true)
	if err != nil {
		return err
	}
	b, ok := scope.Current(ctx)
	if !ok || b.Ref != (scope.ScopeRef{TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID}) {
		return scope.ErrDenied
	}
	tag, err := ex.Exec(ctx, `UPDATE pangolin_events.inbox SET state='processed',processed_at=$8,version=version+1 WHERE consumer_group=$1 AND event_id=$2 AND version=$3 AND state='pending' AND fingerprint=$4 AND tenant_id=$5 AND scope_kind=$6 AND scope_id=$7`, c.Group, c.ID, c.Version, c.Fingerprint, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, s.now())
	if err == nil && tag.RowsAffected() != 1 {
		return inbox.ErrContentConflict
	}
	return err
}
func (s *Store) Retry(ctx context.Context, c inbox.Candidate, maxAttempts int, delay time.Duration) error {
	if maxAttempts <= 0 || delay < 0 || c.Group == "" || c.ID == "" {
		return inbox.ErrUnavailable
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	e := c.Envelope
	if s.rlsMode.Effective() == database.RLSEnforced {
		if _, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id',$1,true),set_config('app.scope_kind',$2,true),set_config('app.scope_id',$3,true)`, e.TenantID, e.ScopeKind, e.ScopeID); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE pangolin_events.inbox SET attempts=attempts+1,state=CASE WHEN attempts+1 >= $4 THEN 'dead' ELSE 'pending' END,next_attempt_at=$5,version=version+1 WHERE consumer_group=$1 AND event_id=$2 AND state='pending' AND version=$3 AND fingerprint=$6`, c.Group, c.ID, c.Version, maxAttempts, s.now().Add(delay), c.Fingerprint)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
