package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// MisfirePolicy determines how CronScheduler handles missed fire times after
// downtime or leader failover.
type MisfirePolicy string

const (
	MisfireSkip     MisfirePolicy = "skip"
	MisfireFireOnce MisfirePolicy = "fire_once"
	MisfireFireAll  MisfirePolicy = "fire_all"
)

// CronSchedule is a compiled 5-field POSIX cron expression
// (minute, hour, day-of-month, month, day-of-week).
type CronSchedule struct {
	expr    string
	minutes uint64 // bits 0..59
	hours   uint32 // bits 0..23
	dom     uint32 // bits 1..31
	months  uint16 // bits 1..12
	dow     uint8  // bits 0..6 (0 = Sunday)
	domWild bool
	dowWild bool
}

// String returns the canonical cron expression string.
func (c CronSchedule) String() string { return c.expr }

// ParseCron parses a standard 5-field cron expression or macro
// (@hourly, @daily, @weekly, @monthly, @yearly) using pure Go stdlib.
func ParseCron(expr string) (CronSchedule, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return CronSchedule{}, fmt.Errorf("%w: empty cron expression", ErrInvalid)
	}
	switch trimmed {
	case "@yearly", "@annually":
		trimmed = "0 0 1 1 *"
	case "@monthly":
		trimmed = "0 0 1 * *"
	case "@weekly":
		trimmed = "0 0 * * 0"
	case "@daily", "@midnight":
		trimmed = "0 0 * * *"
	case "@hourly":
		trimmed = "0 * * * *"
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return CronSchedule{}, fmt.Errorf("%w: cron requires 5 fields, got %d", ErrInvalid, len(fields))
	}

	minMask, err := parseCronField(fields[0], 0, 59, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("%w: minute: %v", ErrInvalid, err)
	}
	hourMask, err := parseCronField(fields[1], 0, 23, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("%w: hour: %v", ErrInvalid, err)
	}
	domMask, err := parseCronField(fields[2], 1, 31, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("%w: day-of-month: %v", ErrInvalid, err)
	}
	monthMask, err := parseCronField(fields[3], 1, 12, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("%w: month: %v", ErrInvalid, err)
	}
	dowMask, err := parseCronField(fields[4], 0, 6, true)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("%w: day-of-week: %v", ErrInvalid, err)
	}

	return CronSchedule{
		expr:    trimmed,
		minutes: minMask,
		hours:   uint32(hourMask),
		dom:     uint32(domMask),
		months:  uint16(monthMask),
		dow:     uint8(dowMask),
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}, nil
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseCronField(field string, minVal, maxVal int, allowSevenAsZero bool) (uint64, error) {
	if field == "" {
		return 0, errors.New("empty field")
	}
	maxStep := maxVal - minVal + 1
	var mask uint64
	for _, part := range strings.Split(field, ",") {
		if part == "" {
			return 0, errors.New("empty list item")
		}
		step := 1
		hasStep := false
		rangePart := part
		if strings.Contains(part, "/") {
			hasStep = true
			pieces := strings.Split(part, "/")
			if len(pieces) != 2 || !isASCIIDigits(pieces[1]) {
				return 0, fmt.Errorf("invalid step %q", part)
			}
			var err error
			step, err = strconv.Atoi(pieces[1])
			if err != nil || step <= 0 || step > maxStep {
				return 0, fmt.Errorf("invalid step value %q", pieces[1])
			}
			rangePart = pieces[0]
		}

		var start, end int
		switch {
		case rangePart == "*":
			start, end = minVal, maxVal
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return 0, fmt.Errorf("invalid range %q", rangePart)
			}
			var err error
			start, err = parseCronNumRaw(bounds[0], minVal, maxVal, allowSevenAsZero)
			if err != nil {
				return 0, err
			}
			end, err = parseCronNumRaw(bounds[1], minVal, maxVal, allowSevenAsZero)
			if err != nil {
				return 0, err
			}
			if end < start {
				return 0, fmt.Errorf("range end < start in %q", rangePart)
			}
		default:
			v, err := parseCronNumRaw(rangePart, minVal, maxVal, allowSevenAsZero)
			if err != nil {
				return 0, err
			}
			start = v
			if hasStep {
				if allowSevenAsZero && start == 7 {
					end = 7
				} else {
					end = maxVal
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			bit := v
			if allowSevenAsZero && bit == 7 {
				bit = 0
			}
			mask |= 1 << uint(bit)
		}
	}
	if mask == 0 {
		return 0, errors.New("field matched no values")
	}
	return mask, nil
}

func parseCronNumRaw(s string, minVal, maxVal int, allowSevenAsZero bool) (int, error) {
	if !isASCIIDigits(s) {
		return 0, fmt.Errorf("invalid number %q", s)
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid number %q", s)
	}
	hi := maxVal
	if allowSevenAsZero {
		hi = 7
	}
	if v < minVal || v > hi {
		return 0, fmt.Errorf("value %d outside [%d,%d]", v, minVal, hi)
	}
	return v, nil
}

func (c CronSchedule) matchDay(day, dow int) bool {
	domMatch := (c.dom & (1 << uint(day))) != 0
	dowMatch := (c.dow & (1 << uint(dow))) != 0
	if c.domWild && c.dowWild {
		return true
	}
	if c.domWild {
		return dowMatch
	}
	if c.dowWild {
		return domMatch
	}
	return domMatch || dowMatch
}

// Next returns the next activation instant strictly after `after` in loc,
// accurately navigating DST spring-forward gaps and fall-back overlaps.
// Returns the zero time if no match exists within 8 years (e.g. Feb 31).
func (c CronSchedule) Next(after time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	// Start at the next whole minute strictly after `after` in loc.
	base := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	year, month, day := base.Date()
	hour, minute, _ := base.Clock()
	maxYear := year + 8

	for year <= maxYear {
		// Match month.
		if (c.months & (1 << uint(month))) == 0 {
			month++
			if month > time.December {
				month = time.January
				year++
			}
			day, hour, minute = 1, 0, 0
			continue
		}

		// Validate day exists in this year/month (handles Feb 29, 30-day months).
		daysInMonth := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
		if day > daysInMonth {
			month++
			if month > time.December {
				month = time.January
				year++
			}
			day, hour, minute = 1, 0, 0
			continue
		}

		// Match day-of-month / day-of-week using civil weekday.
		weekday := int(time.Date(year, month, day, 12, 0, 0, 0, time.UTC).Weekday())
		if !c.matchDay(day, weekday) {
			day++
			hour, minute = 0, 0
			continue
		}

		// Match hour.
		if (c.hours & (1 << uint(hour))) == 0 {
			hour++
			minute = 0
			if hour > 23 {
				day++
				hour = 0
			}
			continue
		}

		// Match minute.
		if (c.minutes & (1 << uint(minute))) == 0 {
			minute++
			if minute > 59 {
				hour++
				minute = 0
				if hour > 23 {
					day++
					hour = 0
				}
			}
			continue
		}

		// Construct local wall-clock instant in loc.
		cand := time.Date(year, month, day, hour, minute, 0, 0, loc)
		// Spring-forward DST gap check: Go normalizes nonexistent wall times
		// (e.g. 02:30 -> 03:30 or 01:30). If the resolved clock differs from
		// the target wall-clock, skip the nonexistent wall-clock minute cleanly.
		cY, cM, cD := cand.Date()
		cH, cMin, _ := cand.Clock()
		if cY == year && cM == month && cD == day && cH == hour && cMin == minute {
			if cand.After(after) {
				return cand
			}
			// DST fall-back ambiguous second hour: Go's time.Date resolves
			// ambiguous wall times to the earlier (DST) offset. When cand <= after,
			// probe the post-transition offset and return it if it shares the
			// exact same wall clock and is strictly after `after`.
			_, off1 := cand.Zone()
			_, off2 := cand.Add(3 * time.Hour).Zone()
			if off1 > off2 {
				alt := cand.Add(time.Duration(off1-off2) * time.Second)
				aY, aM, aD := alt.Date()
				aH, aMin, _ := alt.Clock()
				if aY == year && aM == month && aD == day && aH == hour && aMin == minute && alt.After(after) {
					return alt
				}
			}
		}

		// Advance 1 wall-clock minute and continue search.
		minute++
		if minute > 59 {
			minute = 0
			hour++
			if hour > 23 {
				hour = 0
				day++
			}
		}
	}
	return time.Time{}
}

// ScheduledJob defines one recurring cron job template.
type ScheduledJob struct {
	Name            string
	CronExpr        string
	JobType         string
	SchemaVersion   int
	Payload         json.RawMessage
	DeadlineWindow  time.Duration // Added to max(fireAt, now) to compute Job.Deadline (default 5m).
	PerTenant       bool          // When true, expands independently per tenant timezone & ScopeRef.
	FixedOwner      scope.ScopeRef
	Actor           scope.PrincipalRef
	Misfire         MisfirePolicy  // Defaults to MisfireFireOnce.
	MaxMisfireBurst int            // Cap for MisfireFireAll (default 10).
	Timezone        *time.Location // Used when PerTenant == false (default UTC).
}

// CronStateStore persists last fired timestamps and idempotency guards for
// recurring schedules across instances.
type CronStateStore interface {
	GetLastFired(ctx context.Context, scheduleName, tenantID string) (time.Time, bool, error)
	MarkDispatched(ctx context.Context, scheduleName, tenantID string, fireAt time.Time, dispatchKey string) (bool, error)
}

// CronControlState holds operator pause/resume and manual trigger state for a
// Cron schedule.
type CronControlState struct {
	Paused          bool
	ManualTriggerAt *time.Time
}

// CronControlStore is optionally implemented by CronStateStore backends to
// honor operator pause/resume and deduplicated manual triggers during Tick.
type CronControlStore interface {
	GetCronControl(ctx context.Context, scheduleName string) (CronControlState, bool, error)
	RecordManualDispatch(ctx context.Context, scheduleName, tenantID string, firedAt time.Time, dispatchKey string) (bool, error)
	ConsumeManualTrigger(ctx context.Context, scheduleName string, triggerAt time.Time) (bool, error)
}

// PendingManualTrigger represents one accepted, unconsumed manual trigger request.
type PendingManualTrigger struct {
	ID          string
	Schedule    string
	IsGlobal    bool
	Owner       scope.ScopeRef
	RequestedAt time.Time
}

// CronScopedControlStore extends CronControlStore with owner-scoped pause
// checks and queued manual trigger requests.
type CronScopedControlStore interface {
	CronControlStore
	IsOwnerPaused(ctx context.Context, scheduleName string, owner scope.ScopeRef) (bool, error)
	ListPendingManualTriggers(ctx context.Context, scheduleName string) ([]PendingManualTrigger, error)
	ConsumeManualTriggerByID(ctx context.Context, triggerID string, consumedAt time.Time) (bool, error)
}

// TenantEnumerator lists active tenant IDs for PerTenant scheduled jobs.
type TenantEnumerator func(ctx context.Context) ([]string, error)

// TimezoneResolver resolves a tenant's IANA timezone (defaulting to UTC).
type TimezoneResolver func(ctx context.Context, tenantID string) (*time.Location, error)

// EnqueueFunc enqueues one expanded Job into the job queue.
type EnqueueFunc func(ctx context.Context, job Job) error

// TickError records an isolated failure for a single schedule/tenant pair.
type TickError struct {
	Schedule string
	TenantID string
	Err      error
}

// TickReport summarizes one leader tick of CronScheduler.
type TickReport struct {
	Leader     bool
	Dispatched int
	Skipped    int
	Errors     []TickError
}

// CronScheduler coordinates recurring jobs with multi-instance leader election,
// DST-aware cron evaluation, misfire handling, and per-tenant fault-isolated fan-out.
type CronScheduler struct {
	locker    lock.Locker
	leaderKey string
	leaderTTL time.Duration
	state     CronStateStore
	enqueue   EnqueueFunc
	tenants   TenantEnumerator
	timezones TimezoneResolver
	clock     clock.Clock

	mu        sync.RWMutex
	schedules []compiledSchedule
}

type compiledSchedule struct {
	def  ScheduledJob
	cron CronSchedule
}

// CronSchedulerOption customizes CronScheduler.
type CronSchedulerOption func(*CronScheduler)

func WithCronLeaderKey(key string, ttl time.Duration) CronSchedulerOption {
	return func(s *CronScheduler) {
		if key != "" {
			s.leaderKey = key
		}
		if ttl > 0 {
			s.leaderTTL = ttl
		}
	}
}

func WithCronTenants(enum TenantEnumerator, tz TimezoneResolver) CronSchedulerOption {
	return func(s *CronScheduler) {
		s.tenants = enum
		s.timezones = tz
	}
}

func WithCronClock(c clock.Clock) CronSchedulerOption {
	return func(s *CronScheduler) {
		if c != nil {
			s.clock = c
		}
	}
}

// NewCronScheduler creates a leader-elected CronScheduler.
func NewCronScheduler(locker lock.Locker, state CronStateStore, enqueue EnqueueFunc, opts ...CronSchedulerOption) (*CronScheduler, error) {
	if locker == nil || state == nil || enqueue == nil {
		return nil, ErrInvalid
	}
	s := &CronScheduler{
		locker:    locker,
		leaderKey: "pangolin:jobs:cron:leader",
		leaderTTL: 30 * time.Second,
		state:     state,
		enqueue:   enqueue,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.clock = clock.Effective(s.clock)
	return s, nil
}

// Register validates and adds a recurring ScheduledJob.
func (s *CronScheduler) Register(def ScheduledJob) error {
	if strings.TrimSpace(def.Name) == "" || strings.TrimSpace(def.JobType) == "" || def.SchemaVersion <= 0 {
		return ErrInvalid
	}
	parsed, err := ParseCron(def.CronExpr)
	if err != nil {
		return err
	}
	if def.Misfire == "" {
		def.Misfire = MisfireFireOnce
	}
	if def.Misfire != MisfireSkip && def.Misfire != MisfireFireOnce && def.Misfire != MisfireFireAll {
		return ErrInvalid
	}
	if def.MaxMisfireBurst <= 0 {
		def.MaxMisfireBurst = 10
	}
	if def.DeadlineWindow <= 0 {
		def.DeadlineWindow = 5 * time.Minute
	}
	if len(def.Payload) == 0 {
		def.Payload = json.RawMessage(`{}`)
	}
	if !json.Valid(def.Payload) {
		return ErrInvalid
	}
	if def.Actor.ID == "" {
		def.Actor = scope.PrincipalRef{Kind: "service", ID: "cron-scheduler"}
	}
	if !def.PerTenant && scope.Validate(def.FixedOwner) != nil {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.schedules {
		if existing.def.Name == def.Name {
			return fmt.Errorf("%w: duplicate schedule %q", ErrInvalid, def.Name)
		}
	}
	s.schedules = append(s.schedules, compiledSchedule{def: def, cron: parsed})
	return nil
}

// Tick acquires the leader lock (preventing duplicate multi-instance dispatch),
// evaluates all registered schedules as of now, and dispatches due jobs.
// If another instance holds the leader lock, Tick returns Leader=false with nil error.
func (s *CronScheduler) Tick(ctx context.Context) (TickReport, error) {
	if ctx == nil {
		return TickReport{}, ErrInvalid
	}
	lease, err := s.locker.Acquire(ctx, s.leaderKey, s.leaderTTL)
	if errors.Is(err, lock.ErrNotAcquired) {
		return TickReport{Leader: false}, nil
	}
	if err != nil {
		return TickReport{}, err
	}
	defer func() {
		_ = lease.Release(context.WithoutCancel(ctx))
	}()

	now := s.clock.Now().UTC()
	rep := TickReport{Leader: true}

	s.mu.RLock()
	list := append([]compiledSchedule(nil), s.schedules...)
	s.mu.RUnlock()

	ctrlStore, hasCtrlStore := s.state.(CronControlStore)
	scopedCtrl, hasScopedCtrl := s.state.(CronScopedControlStore)
	for _, cs := range list {
		if hasCtrlStore {
			ctrl, hasCtrl, cerr := ctrlStore.GetCronControl(ctx, cs.def.Name)
			if cerr != nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: cerr})
				continue
			}
			if hasScopedCtrl {
				triggers, terr := scopedCtrl.ListPendingManualTriggers(ctx, cs.def.Name)
				if terr != nil {
					rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: terr})
					continue
				}
				hasGlobalTrigger := false
				for _, trig := range triggers {
					if trig.IsGlobal {
						hasGlobalTrigger = true
					}
					s.dispatchPendingManualTrigger(ctx, scopedCtrl, cs, trig, now, &rep)
				}
				if !hasGlobalTrigger && hasCtrl && ctrl.ManualTriggerAt != nil {
					// Defense-in-depth fallback for pre-4960013 manual_trigger_at markers.
					s.dispatchManual(ctx, ctrlStore, cs, *ctrl.ManualTriggerAt, now, &rep)
				}
			} else if hasCtrl && ctrl.ManualTriggerAt != nil {
				s.dispatchManual(ctx, ctrlStore, cs, *ctrl.ManualTriggerAt, now, &rep)
			}
			if hasCtrl && ctrl.Paused {
				rep.Skipped++
				continue
			}
		}
		if !cs.def.PerTenant {
			if hasScopedCtrl {
				paused, perr := scopedCtrl.IsOwnerPaused(ctx, cs.def.Name, cs.def.FixedOwner)
				if perr != nil {
					rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: cs.def.FixedOwner.TenantID, Err: perr})
					continue
				}
				if paused {
					rep.Skipped++
					continue
				}
			}
			loc := cs.def.Timezone
			if loc == nil {
				loc = time.UTC
			}
			s.evalOne(ctx, cs, cs.def.FixedOwner, loc, now, &rep)
			continue
		}
		if s.tenants == nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: ErrInvalid})
			continue
		}
		tenants, err := s.tenants(ctx)
		if err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
			continue
		}
		// Per-tenant fan-out with strict fault isolation per tenant.
		for _, tid := range tenants {
			owner := scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid}
			if hasScopedCtrl {
				paused, perr := scopedCtrl.IsOwnerPaused(ctx, cs.def.Name, owner)
				if perr != nil {
					rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: tid, Err: perr})
					continue
				}
				if paused {
					rep.Skipped++
					continue
				}
			}
			loc := time.UTC
			if s.timezones != nil {
				resolved, err := s.timezones(ctx, tid)
				if err != nil {
					rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: tid, Err: err})
					continue
				}
				if resolved != nil {
					loc = resolved
				}
			}
			s.evalOne(ctx, cs, owner, loc, now, &rep)
		}
	}
	return rep, nil
}

func (s *CronScheduler) dispatchPendingManualTrigger(ctx context.Context, ctrlStore CronScopedControlStore, cs compiledSchedule, trig PendingManualTrigger, now time.Time, rep *TickReport) {
	var owners []scope.ScopeRef
	if trig.IsGlobal {
		if !cs.def.PerTenant {
			owners = []scope.ScopeRef{cs.def.FixedOwner}
		} else {
			if s.tenants == nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: ErrInvalid})
				return
			}
			tenants, err := s.tenants(ctx)
			if err != nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
				return
			}
			owners = make([]scope.ScopeRef, 0, len(tenants))
			for _, tid := range tenants {
				owners = append(owners, scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
			}
		}
	} else {
		if !cs.def.PerTenant {
			if trig.Owner == cs.def.FixedOwner {
				owners = []scope.ScopeRef{cs.def.FixedOwner}
			} else {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: trig.Owner.TenantID, Err: scope.ErrDenied})
				if _, err := ctrlStore.ConsumeManualTriggerByID(ctx, trig.ID, now); err != nil {
					rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
				}
				return
			}
		} else {
			if s.tenants == nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: ErrInvalid})
				return
			}
			tenants, err := s.tenants(ctx)
			if err != nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
				return
			}
			if slices.Contains(tenants, trig.Owner.TenantID) {
				owners = []scope.ScopeRef{trig.Owner}
			} else {
				rep.Errors = append(rep.Errors, TickError{
					Schedule: cs.def.Name,
					TenantID: trig.Owner.TenantID,
					Err:      fmt.Errorf("%w: manual trigger %s target tenant %q not active", ErrInvalid, trig.ID, trig.Owner.TenantID),
				})
				return
			}
		}
	}
	allOK := true
	for _, owner := range owners {
		dispatchKey := buildManualTriggerDispatchKey(cs.def.Name, owner.TenantID, trig.ID)
		job := Job{
			ID:          dispatchKey,
			Type:        cs.def.JobType,
			Version:     cs.def.SchemaVersion,
			Owner:       owner,
			Actor:       cs.def.Actor,
			Payload:     cs.def.Payload,
			DueAt:       now,
			Deadline:    now.Add(cs.def.DeadlineWindow),
			OperationID: dispatchKey,
		}
		alreadyEnqueued := false
		if err := s.enqueue(ctx, job); err != nil {
			if dbport.IsUniqueViolation(err) {
				alreadyEnqueued = true
			} else {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
				allOK = false
				continue
			}
		}
		fresh, err := ctrlStore.RecordManualDispatch(ctx, cs.def.Name, owner.TenantID, now, dispatchKey)
		if err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
			allOK = false
			continue
		}
		if fresh && !alreadyEnqueued {
			rep.Dispatched++
		}
	}
	if allOK {
		if _, err := ctrlStore.ConsumeManualTriggerByID(ctx, trig.ID, now); err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
		}
	}
}

func buildManualTriggerDispatchKey(scheduleName, tenantID, triggerID string) string {
	raw := fmt.Sprintf("manual:%s:%s:%s", scheduleName, tenantID, triggerID)
	if len(raw) <= 160 {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("manual:h:%x", sum[:24])
}

func (s *CronScheduler) dispatchManual(ctx context.Context, ctrlStore CronControlStore, cs compiledSchedule, trigAt, now time.Time, rep *TickReport) {
	var owners []scope.ScopeRef
	if !cs.def.PerTenant {
		owners = []scope.ScopeRef{cs.def.FixedOwner}
	} else {
		if s.tenants == nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: ErrInvalid})
			return
		}
		tenants, err := s.tenants(ctx)
		if err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
			return
		}
		owners = make([]scope.ScopeRef, 0, len(tenants))
		for _, tid := range tenants {
			owners = append(owners, scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
		}
	}
	allOK := true
	trigMicro := trigAt.UTC().UnixMicro()
	for _, owner := range owners {
		dispatchKey := buildDispatchKey("manual", cs.def.Name, owner.TenantID, trigMicro)
		job := Job{
			ID:          dispatchKey,
			Type:        cs.def.JobType,
			Version:     cs.def.SchemaVersion,
			Owner:       owner,
			Actor:       cs.def.Actor,
			Payload:     cs.def.Payload,
			DueAt:       now,
			Deadline:    now.Add(cs.def.DeadlineWindow),
			OperationID: dispatchKey,
		}
		alreadyEnqueued := false
		if err := s.enqueue(ctx, job); err != nil {
			if dbport.IsUniqueViolation(err) {
				alreadyEnqueued = true
			} else {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
				allOK = false
				continue
			}
		}
		fresh, err := ctrlStore.RecordManualDispatch(ctx, cs.def.Name, owner.TenantID, now, dispatchKey)
		if err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
			allOK = false
			continue
		}
		if fresh && !alreadyEnqueued {
			rep.Dispatched++
		}
	}
	if allOK {
		if _, err := ctrlStore.ConsumeManualTrigger(ctx, cs.def.Name, trigAt); err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, Err: err})
		}
	}
}

func buildDispatchKey(prefix, scheduleName, tenantID string, unixSec int64) string {
	raw := fmt.Sprintf("%s:%s:%s:%d", prefix, scheduleName, tenantID, unixSec)
	if len(raw) <= 160 {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%s:h:%x:%d", prefix, sum[:24], unixSec)
}

func (s *CronScheduler) evalOne(ctx context.Context, cs compiledSchedule, owner scope.ScopeRef, loc *time.Location, now time.Time, rep *TickReport) {
	last, hasLast, err := s.state.GetLastFired(ctx, cs.def.Name, owner.TenantID)
	if err != nil {
		rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
		return
	}
	// First observation: check if the previous minute boundary up to now matches.
	if !hasLast {
		last = now.Add(-time.Minute)
	}

	// Advance cursor all the way through now in O(1) memory using a bounded
	// ring buffer retaining only the latest occurrences needed by the policy.
	keep := 1
	if cs.def.Misfire == MisfireFireAll {
		keep = cs.def.MaxMisfireBurst
	}
	ring := make([]time.Time, keep)
	totalDue := 0
	cursor := last
	for {
		next := cs.cron.Next(cursor, loc)
		if next.IsZero() || next.After(now) || !next.After(cursor) {
			break
		}
		ring[totalDue%keep] = next.UTC()
		totalDue++
		cursor = next
	}
	if totalDue == 0 {
		return
	}

	kept := min(totalDue, keep)
	due := make([]time.Time, kept)
	startIdx := 0
	if totalDue > keep {
		startIdx = totalDue % keep
	}
	for i := range kept {
		due[i] = ring[(startIdx+i)%keep]
	}
	olderSkipped := totalDue - kept

	var toFire []time.Time
	switch cs.def.Misfire {
	case MisfireSkip:
		// Only fire the latest occurrence if it is within the current minute; skip older misfires.
		latest := due[len(due)-1]
		if now.Sub(latest) < time.Minute {
			toFire = []time.Time{latest}
			rep.Skipped += olderSkipped
		} else {
			// Advance watermark past skipped misfires without enqueuing.
			skipKey := buildDispatchKey("skip", cs.def.Name, owner.TenantID, latest.Unix())
			if _, err := s.state.MarkDispatched(ctx, cs.def.Name, owner.TenantID, latest, skipKey); err != nil {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
				return
			}
			rep.Skipped += totalDue
			return
		}
	case MisfireFireOnce:
		// Coalesce all missed occurrences into the most recent due occurrence.
		toFire = []time.Time{due[len(due)-1]}
		rep.Skipped += olderSkipped
	case MisfireFireAll:
		toFire = due
		rep.Skipped += olderSkipped
	}

	for _, fireAt := range toFire {
		dispatchKey := buildDispatchKey("cron", cs.def.Name, owner.TenantID, fireAt.Unix())
		deadlineBase := fireAt
		if now.After(deadlineBase) {
			deadlineBase = now
		}
		job := Job{
			ID:          dispatchKey,
			Type:        cs.def.JobType,
			Version:     cs.def.SchemaVersion,
			Owner:       owner,
			Actor:       cs.def.Actor,
			Payload:     cs.def.Payload,
			DueAt:       fireAt,
			Deadline:    deadlineBase.Add(cs.def.DeadlineWindow),
			OperationID: dispatchKey,
		}
		// Enqueue BEFORE marking dispatched so a transient ErrCapacity or DB
		// failure never advances the watermark or permanently drops the job.
		// Unique/PK violations on deterministic job.ID == dispatchKey mean the
		// job was already enqueued on an earlier interrupted attempt.
		alreadyEnqueued := false
		if err := s.enqueue(ctx, job); err != nil {
			if dbport.IsUniqueViolation(err) {
				alreadyEnqueued = true
			} else {
				rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
				return
			}
		}
		fresh, err := s.state.MarkDispatched(ctx, cs.def.Name, owner.TenantID, fireAt, dispatchKey)
		if err != nil {
			rep.Errors = append(rep.Errors, TickError{Schedule: cs.def.Name, TenantID: owner.TenantID, Err: err})
			return
		}
		if fresh && !alreadyEnqueued {
			rep.Dispatched++
		}
	}
}

// MemoryCronStateStore is an in-process CronStateStore for unit tests.
type MemoryCronStateStore struct {
	mu         sync.Mutex
	lastFired  map[string]time.Time
	dispatched map[string]struct{}
}

func NewMemoryCronStateStore() *MemoryCronStateStore {
	return &MemoryCronStateStore{
		lastFired:  make(map[string]time.Time),
		dispatched: make(map[string]struct{}),
	}
}

func (m *MemoryCronStateStore) GetLastFired(_ context.Context, scheduleName, tenantID string) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.lastFired[scheduleName+"|"+tenantID]
	return t, ok, nil
}

func (m *MemoryCronStateStore) MarkDispatched(_ context.Context, scheduleName, tenantID string, fireAt time.Time, dispatchKey string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.dispatched[dispatchKey]; exists {
		return false, nil
	}
	m.dispatched[dispatchKey] = struct{}{}
	k := scheduleName + "|" + tenantID
	if fireAt.After(m.lastFired[k]) {
		m.lastFired[k] = fireAt.UTC()
	}
	return true, nil
}

var _ CronStateStore = (*MemoryCronStateStore)(nil)
