package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// CronControl stores pause/resume state and manual trigger timestamps for Cron schedules.
type CronControl struct {
	ScheduleName    string     `json:"schedule_name"`
	Paused          bool       `json:"paused"`
	ManualTriggerAt *time.Time `json:"manual_trigger_at,omitempty"`
	UpdatedBy       string     `json:"updated_by,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func (s *CronStore) controlsTable() string {
	return s.Dialect.Effective().Table("pangolin_jobs", "cron_controls")
}

func (s *CronStore) ownerControlsTable() string {
	return s.Dialect.Effective().Table("pangolin_jobs", "cron_owner_controls")
}

func (s *CronStore) manualTriggersTable() string {
	return s.Dialect.Effective().Table("pangolin_jobs", "cron_manual_triggers")
}

// SetPaused pauses or resumes a Cron schedule across all worker instances.
func (s *CronStore) SetPaused(ctx context.Context, scheduleName string, paused bool, actorID string, now time.Time) error {
	if strings.TrimSpace(scheduleName) == "" {
		return jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, paused, updated_by, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE paused = VALUES(paused), updated_by = VALUES(updated_by), updated_at = VALUES(updated_at)",
			s.controlsTable(), d.Placeholders(1, 4),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, paused, updated_by, updated_at) VALUES (%s) "+
				"ON CONFLICT (schedule_name) DO UPDATE SET paused = EXCLUDED.paused, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at",
			s.controlsTable(), d.Placeholders(1, 4),
		)
	}
	_, err := s.DB.ExecContext(ctx, q, scheduleName, paused, actorID, ts)
	return err
}

// TriggerNow records an audited manual trigger request for scheduleName.
func (s *CronStore) TriggerNow(ctx context.Context, scheduleName, actorID string, now time.Time) error {
	if strings.TrimSpace(scheduleName) == "" {
		return jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, paused, manual_trigger_at, updated_by, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE manual_trigger_at = VALUES(manual_trigger_at), updated_by = VALUES(updated_by), updated_at = VALUES(updated_at)",
			s.controlsTable(), d.Placeholders(1, 5),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, paused, manual_trigger_at, updated_by, updated_at) VALUES (%s) "+
				"ON CONFLICT (schedule_name) DO UPDATE SET manual_trigger_at = EXCLUDED.manual_trigger_at, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at",
			s.controlsTable(), d.Placeholders(1, 5),
		)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, q, scheduleName, false, ts, actorID, ts); err != nil {
		return err
	}
	ins := fmt.Sprintf(
		"INSERT INTO %s (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at) VALUES (%s)",
		s.manualTriggersTable(), d.Placeholders(1, 9),
	)
	if _, err := tx.ExecContext(ctx, ins, "cmt_"+rand.Text(), scheduleName, true, "", "", "", actorID, ts, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// SetOwnerPaused pauses or resumes a Cron schedule strictly for owner.
func (s *CronStore) SetOwnerPaused(ctx context.Context, scheduleName string, owner scope.ScopeRef, paused bool, actorID string, now time.Time) error {
	if strings.TrimSpace(scheduleName) == "" || scope.Validate(owner) != nil {
		return jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, scope_kind, scope_id, paused, updated_by, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE paused = VALUES(paused), updated_by = VALUES(updated_by), updated_at = VALUES(updated_at)",
			s.ownerControlsTable(), d.Placeholders(1, 7),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, scope_kind, scope_id, paused, updated_by, updated_at) VALUES (%s) "+
				"ON CONFLICT (schedule_name, tenant_id, scope_kind, scope_id) DO UPDATE SET paused = EXCLUDED.paused, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at",
			s.ownerControlsTable(), d.Placeholders(1, 7),
		)
	}
	_, err := s.DB.ExecContext(ctx, q, scheduleName, owner.TenantID, owner.Kind, owner.ID, paused, actorID, ts)
	return err
}

// TriggerOwnerNow queues a new owner-scoped manual trigger request without
// overwriting earlier accepted requests or unpausing an owner's schedule.
func (s *CronStore) TriggerOwnerNow(ctx context.Context, scheduleName string, owner scope.ScopeRef, actorID string, now time.Time) error {
	if strings.TrimSpace(scheduleName) == "" || scope.Validate(owner) != nil {
		return jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ins := fmt.Sprintf(
		"INSERT INTO %s (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at) VALUES (%s)",
		s.manualTriggersTable(), d.Placeholders(1, 9),
	)
	if _, err := tx.ExecContext(ctx, ins, "cmt_"+rand.Text(), scheduleName, false, owner.TenantID, owner.Kind, owner.ID, actorID, ts, nil); err != nil {
		return err
	}
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, scope_kind, scope_id, paused, updated_by, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE updated_by = VALUES(updated_by), updated_at = VALUES(updated_at)",
			s.ownerControlsTable(), d.Placeholders(1, 7),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, scope_kind, scope_id, paused, updated_by, updated_at) VALUES (%s) "+
				"ON CONFLICT (schedule_name, tenant_id, scope_kind, scope_id) DO UPDATE SET updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at",
			s.ownerControlsTable(), d.Placeholders(1, 7),
		)
	}
	if _, err := tx.ExecContext(ctx, q, scheduleName, owner.TenantID, owner.Kind, owner.ID, false, actorID, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// IsOwnerPaused reports whether owner has paused scheduleName.
func (s *CronStore) IsOwnerPaused(ctx context.Context, scheduleName string, owner scope.ScopeRef) (bool, error) {
	if strings.TrimSpace(scheduleName) == "" || scope.Validate(owner) != nil {
		return false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT paused FROM %s WHERE schedule_name = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.ownerControlsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var rawPaused any
	if err := s.DB.QueryRowContext(ctx, q, scheduleName, owner.TenantID, owner.Kind, owner.ID).Scan(&rawPaused); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	paused, err := dbport.ParseBool(rawPaused)
	if err != nil {
		return false, err
	}
	return paused, nil
}

// ListOwnerCronControls returns Cron control states belonging strictly to owner.
func (s *CronStore) ListOwnerCronControls(ctx context.Context, owner scope.ScopeRef) ([]CronControl, error) {
	if scope.Validate(owner) != nil {
		return nil, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT c.schedule_name, c.paused, "+
			"(SELECT MAX(t.requested_at) FROM %s t WHERE t.schedule_name = c.schedule_name AND t.is_global = %s AND t.tenant_id = c.tenant_id AND t.scope_kind = c.scope_kind AND t.scope_id = c.scope_id AND t.consumed_at IS NULL) AS manual_trigger_at, "+
			"c.updated_by, c.updated_at FROM %s c WHERE c.tenant_id = %s AND c.scope_kind = %s AND c.scope_id = %s ORDER BY c.schedule_name",
		s.manualTriggersTable(), d.Placeholder(1), s.ownerControlsTable(), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := s.DB.QueryContext(ctx, q, false, owner.TenantID, owner.Kind, owner.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []CronControl
	for rows.Next() {
		var cc CronControl
		var rawPaused, rawTrig, rawU any
		if err := rows.Scan(&cc.ScheduleName, &rawPaused, &rawTrig, &cc.UpdatedBy, &rawU); err != nil {
			return nil, err
		}
		cc.Paused, _ = dbport.ParseBool(rawPaused)
		if rawTrig != nil {
			if ts, err := dbport.ParseTimestamp(rawTrig); err == nil {
				cc.ManualTriggerAt = &ts
			}
		}
		cc.UpdatedAt, _ = dbport.ParseTimestamp(rawU)
		out = append(out, cc)
	}
	return out, rows.Err()
}

// ListPendingManualTriggers returns unconsumed manual triggers for scheduleName in FIFO order.
func (s *CronStore) ListPendingManualTriggers(ctx context.Context, scheduleName string) ([]jobs.PendingManualTrigger, error) {
	if strings.TrimSpace(scheduleName) == "" {
		return nil, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_at FROM %s WHERE schedule_name = %s AND consumed_at IS NULL ORDER BY requested_at ASC, id ASC",
		s.manualTriggersTable(), d.Placeholder(1),
	)
	rows, err := s.DB.QueryContext(ctx, q, scheduleName)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []jobs.PendingManualTrigger
	for rows.Next() {
		var trig jobs.PendingManualTrigger
		var rawGlobal, rawReq any
		if err := rows.Scan(&trig.ID, &trig.Schedule, &rawGlobal, &trig.Owner.TenantID, &trig.Owner.Kind, &trig.Owner.ID, &rawReq); err != nil {
			return nil, err
		}
		isGlobal, err := dbport.ParseBool(rawGlobal)
		if err != nil {
			return nil, err
		}
		reqAt, err := dbport.ParseTimestamp(rawReq)
		if err != nil {
			return nil, err
		}
		trig.IsGlobal = isGlobal
		trig.RequestedAt = reqAt
		out = append(out, trig)
	}
	return out, rows.Err()
}

// ConsumeManualTriggerByID marks a single manual trigger consumed and clears
// cron_controls.manual_trigger_at once no unconsumed global triggers remain.
func (s *CronStore) ConsumeManualTriggerByID(ctx context.Context, triggerID string, consumedAt time.Time) (bool, error) {
	if ctx == nil || strings.TrimSpace(triggerID) == "" {
		return false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, consumedAt.UTC())
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := fmt.Sprintf(
		"UPDATE %s SET consumed_at = %s WHERE id = %s AND consumed_at IS NULL",
		s.manualTriggersTable(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := tx.ExecContext(ctx, q, ts, triggerID)
	if err != nil {
		return false, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if aff == 0 {
		return false, nil
	}
	var (
		schedName string
		rawGlobal any
		rawReq    any
	)
	sel := fmt.Sprintf("SELECT schedule_name, is_global, requested_at FROM %s WHERE id = %s",
		s.manualTriggersTable(), d.Placeholder(1))
	if err := tx.QueryRowContext(ctx, sel, triggerID).Scan(&schedName, &rawGlobal, &rawReq); err != nil {
		return false, err
	}
	isGlobal, err := dbport.ParseBool(rawGlobal)
	if err != nil {
		return false, err
	}
	if isGlobal {
		reqAt, err := dbport.ParseTimestamp(rawReq)
		if err != nil {
			return false, err
		}
		var rem int64
		cntQ := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE schedule_name = %s AND is_global = %s AND consumed_at IS NULL",
			s.manualTriggersTable(), d.Placeholder(1), d.Placeholder(2))
		if err := tx.QueryRowContext(ctx, cntQ, schedName, true).Scan(&rem); err != nil {
			return false, err
		}
		if rem == 0 {
			var rawMax any
			maxQ := fmt.Sprintf("SELECT MAX(requested_at) FROM %s WHERE schedule_name = %s AND is_global = %s AND consumed_at IS NOT NULL",
				s.manualTriggersTable(), d.Placeholder(1), d.Placeholder(2))
			if err := tx.QueryRowContext(ctx, maxQ, schedName, true).Scan(&rawMax); err != nil {
				return false, err
			}
			clearUpTo := reqAt.UTC()
			if rawMax != nil {
				if maxTS, err := dbport.ParseTimestamp(rawMax); err == nil && maxTS.After(clearUpTo) {
					clearUpTo = maxTS.UTC()
				}
			}
			clrQ := fmt.Sprintf(
				"UPDATE %s SET manual_trigger_at = NULL WHERE schedule_name = %s AND manual_trigger_at IS NOT NULL AND manual_trigger_at <= %s",
				s.controlsTable(), d.Placeholder(1), d.Placeholder(2),
			)
			if _, err := tx.ExecContext(ctx, clrQ, schedName, dbport.TimestampParam(d, clearUpTo)); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// GetControl returns the control-plane status for scheduleName.
func (s *CronStore) GetControl(ctx context.Context, scheduleName string) (CronControl, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT schedule_name, paused, manual_trigger_at, updated_by, updated_at FROM %s WHERE schedule_name = %s",
		s.controlsTable(), d.Placeholder(1))
	var cc CronControl
	var rawPaused, rawTrig, rawU any
	if err := s.DB.QueryRowContext(ctx, q, scheduleName).Scan(&cc.ScheduleName, &rawPaused, &rawTrig, &cc.UpdatedBy, &rawU); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CronControl{}, false, nil
		}
		return CronControl{}, false, err
	}
	cc.Paused, _ = dbport.ParseBool(rawPaused)
	if rawTrig != nil {
		if ts, err := dbport.ParseTimestamp(rawTrig); err == nil {
			cc.ManualTriggerAt = &ts
		}
	}
	cc.UpdatedAt, _ = dbport.ParseTimestamp(rawU)
	return cc, true, nil
}

// GetCronControl implements jobs.CronControlStore.
func (s *CronStore) GetCronControl(ctx context.Context, scheduleName string) (jobs.CronControlState, bool, error) {
	cc, found, err := s.GetControl(ctx, scheduleName)
	if err != nil || !found {
		return jobs.CronControlState{}, found, err
	}
	return jobs.CronControlState{
		Paused:          cc.Paused,
		ManualTriggerAt: cc.ManualTriggerAt,
	}, true, nil
}

// RecordManualDispatch records an idempotent manual trigger dispatch key
// without modifying the recurring cron watermark.
func (s *CronStore) RecordManualDispatch(ctx context.Context, scheduleName, tenantID string, firedAt time.Time, dispatchKey string) (bool, error) {
	if ctx == nil || strings.TrimSpace(scheduleName) == "" || strings.TrimSpace(dispatchKey) == "" {
		return false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, firedAt.UTC())
	ins := d.InsertIgnoreSQL(s.dispatchesTable(), []string{"dispatch_key", "schedule_name", "tenant_id", "fired_at"})
	res, err := s.DB.ExecContext(ctx, ins, dispatchKey, scheduleName, tenantID, ts)
	if err != nil {
		return false, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return aff > 0, nil
}

// ConsumeManualTrigger clears manual_trigger_at when it matches or predates triggerAt.
func (s *CronStore) ConsumeManualTrigger(ctx context.Context, scheduleName string, triggerAt time.Time) (bool, error) {
	if ctx == nil || strings.TrimSpace(scheduleName) == "" {
		return false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, triggerAt.UTC())
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := fmt.Sprintf(
		"UPDATE %s SET manual_trigger_at = NULL WHERE schedule_name = %s AND manual_trigger_at IS NOT NULL AND manual_trigger_at <= %s",
		s.controlsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := tx.ExecContext(ctx, q, scheduleName, ts)
	if err != nil {
		return false, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	trigQ := fmt.Sprintf(
		"UPDATE %s SET consumed_at = %s WHERE schedule_name = %s AND is_global = %s AND consumed_at IS NULL AND requested_at <= %s",
		s.manualTriggersTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	trigRes, err := tx.ExecContext(ctx, trigQ, ts, scheduleName, true, ts)
	if err != nil {
		return false, err
	}
	trigAff, err := trigRes.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return aff > 0 || trigAff > 0, nil
}

var _ jobs.CronControlStore = (*CronStore)(nil)
var _ jobs.CronScopedControlStore = (*CronStore)(nil)

// ListCronControls returns all configured Cron control states.
func (s *CronStore) ListCronControls(ctx context.Context) ([]CronControl, error) {
	q := fmt.Sprintf("SELECT schedule_name, paused, manual_trigger_at, updated_by, updated_at FROM %s ORDER BY schedule_name", s.controlsTable())
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []CronControl
	for rows.Next() {
		var cc CronControl
		var rawPaused, rawTrig, rawU any
		if err := rows.Scan(&cc.ScheduleName, &rawPaused, &rawTrig, &cc.UpdatedBy, &rawU); err != nil {
			return nil, err
		}
		cc.Paused, _ = dbport.ParseBool(rawPaused)
		if rawTrig != nil {
			if ts, err := dbport.ParseTimestamp(rawTrig); err == nil {
				cc.ManualTriggerAt = &ts
			}
		}
		cc.UpdatedAt, _ = dbport.ParseTimestamp(rawU)
		out = append(out, cc)
	}
	return out, rows.Err()
}

// ReplayDeadBatch replays a bounded batch of dead jobs inside the active
// authorized UOW, preserving original Job IDs and ScopeRef owners with audit.
func (s *Store) ReplayDeadBatch(ctx context.Context, ids []string, trace string) (int64, error) {
	if len(ids) == 0 || len(ids) > 200 {
		return 0, jobs.ErrInvalid
	}
	if err := s.authorize(ctx, "jobs.replay"); err != nil {
		return 0, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	nowP := dbport.TimestampParam(d, s.now())
	phs := make([]string, len(ids))
	args := []any{false, nowP, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, nowP}
	for i, id := range ids {
		phs[i] = d.Placeholder(7 + i)
		args = append(args, strings.TrimSpace(id))
	}
	q := fmt.Sprintf(
		"UPDATE %s SET state='pending', cancel_requested=%s, attempts=0, due_at=%s, finished_at=NULL, last_error=NULL WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state='dead' AND deadline > %s AND id IN (%s)",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), strings.Join(phs, ","),
	)
	res, err := ex.Exec(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	rec := audit.NewRecorder(d)
	rec.Clock = s.clock
	ar := audit.Record{Action: "jobs.replay_batch", Resource: fmt.Sprintf("jobs:%d", res.RowsAffected), Result: "replayed", Trace: trace}
	if err := rec.Record(ctx, ar); err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}
