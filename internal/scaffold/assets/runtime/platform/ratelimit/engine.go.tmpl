package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// Engine evaluates multi-dimensional layered rate limit policies across global
// and endpoint-bound rules.
type Engine struct {
	store       Store
	failureMode FailureMode
	clock       clock.Clock
	onError     func(context.Context, error)

	mu        sync.RWMutex
	defaults  []Rule
	endpoints map[string][]Rule
}

func (e *Engine) now() time.Time { return clock.Effective(e.clock).Now().UTC() }

// EngineOption customizes Engine behavior.
type EngineOption func(*Engine)

// WithFailureMode selects FailClosed (default) or FailOpen on backend errors.
func WithFailureMode(mode FailureMode) EngineOption {
	return func(e *Engine) {
		if mode == FailOpen || mode == FailClosed {
			e.failureMode = mode
		}
	}
}

// WithClock overrides the clock for deterministic testing.
func WithClock(c clock.Clock) EngineOption {
	return func(e *Engine) {
		if c != nil {
			e.clock = c
		}
	}
}

// WithErrorHook registers an observer invoked when the Store fails.
func WithErrorHook(fn func(context.Context, error)) EngineOption {
	return func(e *Engine) { e.onError = fn }
}

// NewEngine creates a layered rate limiting Engine backed by store.
func NewEngine(store Store, defaultRules []Rule, opts ...EngineOption) (*Engine, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	for _, r := range defaultRules {
		if err := r.Validate(); err != nil {
			return nil, err
		}
	}
	e := &Engine{
		store:       store,
		failureMode: FailClosed,
		defaults:    slices.Clone(defaultRules),
		endpoints:   make(map[string][]Rule),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	e.clock = clock.Effective(e.clock)
	return e, nil
}

// BindEndpoint attaches endpoint-specific rate limit rules (evaluated in
// addition to default rules whenever Subject.Endpoint matches endpoint).
func (e *Engine) BindEndpoint(endpoint string, rules ...Rule) error {
	if strings.TrimSpace(endpoint) != endpoint || endpoint == "" || len(rules) == 0 {
		return ErrInvalid
	}
	for _, r := range rules {
		if err := r.Validate(); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.endpoints[endpoint] = append(slices.Clone(e.endpoints[endpoint]), rules...)
	return nil
}

func dimensionKey(r Rule, sub Subject) (string, bool) {
	switch r.Dimension {
	case DimensionGlobal:
		return "global", true
	case DimensionEdition:
		if sub.Edition == "" {
			return "", false
		}
		if r.Edition != "" && r.Edition != sub.Edition {
			return "", false
		}
		return "edition:" + url.PathEscape(sub.Edition), true
	case DimensionTenant:
		if sub.TenantID == "" {
			return "", false
		}
		return "tenant:" + url.PathEscape(sub.TenantID), true
	case DimensionOrganization:
		if sub.TenantID == "" || sub.OrganizationID == "" {
			return "", false
		}
		return "org:" + url.PathEscape(sub.TenantID) + ":" + url.PathEscape(sub.OrganizationID), true
	case DimensionScope:
		if sub.TenantID == "" || sub.ScopeKind == "" || sub.ScopeID == "" {
			return "", false
		}
		if r.ScopeKind != "" && r.ScopeKind != sub.ScopeKind {
			return "", false
		}
		return "scope:" + url.PathEscape(sub.TenantID) + ":" + url.PathEscape(sub.ScopeKind) + ":" + url.PathEscape(sub.ScopeID), true
	case DimensionUser:
		if sub.UserID == "" {
			return "", false
		}
		return "user:" + url.PathEscape(sub.TenantID) + ":" + url.PathEscape(sub.UserID), true
	case DimensionIP:
		if sub.ClientIP == "" {
			return "", false
		}
		return "ip:" + url.PathEscape(sub.ClientIP), true
	default:
		return "", false
	}
}

// Allow evaluates all applicable default and endpoint-bound rules for sub.
// When all rules pass, the tightest (lowest Remaining) Decision is returned so
// HTTP headers reflect the closest active limit.
func (e *Engine) Allow(ctx context.Context, sub Subject) (Decision, error) {
	if ctx == nil {
		return Decision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}

	e.mu.RLock()
	defaultRules := slices.Clone(e.defaults)
	var endpointRules []Rule
	if sub.Endpoint != "" {
		endpointRules = slices.Clone(e.endpoints[sub.Endpoint])
	}
	e.mu.RUnlock()

	now := e.now().UTC()
	var tightest Decision
	hasDecision := false

	type ruleGroup struct {
		rules        []Rule
		endpointPart string
	}
	groups := make([]ruleGroup, 0, 2)
	if len(defaultRules) > 0 {
		groups = append(groups, ruleGroup{rules: defaultRules, endpointPart: "*"})
	}
	if len(endpointRules) > 0 {
		groups = append(groups, ruleGroup{rules: endpointRules, endpointPart: url.PathEscape(sub.Endpoint)})
	}

	for _, grp := range groups {
		for _, r := range grp.rules {
			dimKey, applies := dimensionKey(r, sub)
			if !applies {
				continue
			}
			key := fmt.Sprintf("rl:%s:%s:%s", url.PathEscape(r.Name), grp.endpointPart, dimKey)
			dec, err := e.evalRule(ctx, key, r, sub, now)
			if err != nil {
				if e.onError != nil {
					e.onError(ctx, err)
				}
				if e.failureMode == FailOpen {
					return Decision{Allowed: true}, nil
				}
				return Decision{Allowed: false}, errors.Join(ErrBackendUnavailable, err)
			}
			dec.Rule = r.Name
			if !dec.Allowed {
				return dec, nil
			}
			if !hasDecision || dec.Remaining < tightest.Remaining {
				tightest = dec
				hasDecision = true
			}
		}
	}

	if !hasDecision {
		return Decision{Allowed: true}, nil
	}
	return tightest, nil
}

func (e *Engine) evalRule(ctx context.Context, key string, r Rule, sub Subject, now time.Time) (Decision, error) {
	cost := r.effectiveCost()
	switch r.Algorithm {
	case FixedWindow:
		return e.store.AllowFixedWindow(ctx, key, r.Limit, cost, r.Window, now)
	case SlidingWindow:
		return e.store.AllowSlidingWindow(ctx, key, r.Limit, cost, r.Window, now)
	case TokenBucket:
		return e.store.AllowTokenBucket(ctx, key, r.Limit, r.effectiveBurst(), cost, r.Window, now)
	case CalendarDay, CalendarMonth:
		label, end, err := CalendarWindowBounds(r.Algorithm, sub.Location, now)
		if err != nil {
			return Decision{}, err
		}
		return e.store.AllowCalendarWindow(ctx, key+":"+label, r.Limit, cost, end, now)
	default:
		return Decision{}, ErrInvalid
	}
}
