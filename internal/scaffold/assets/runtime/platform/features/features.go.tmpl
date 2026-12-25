// Package features evaluates typed product availability after security permission.
package features

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var ErrInvalid = errors.New("FEATURE_INVALID")

type Kind string

const (
	Boolean Kind = "boolean"
	Quota   Kind = "quota"
	Enum    Kind = "enum"
)

// Definition registers a Settings-backed feature evaluated strictly after
// Permission authorization.
type Definition struct {
	// Setting is the backing key in platform/settings.
	Setting string
	// Permission is the mandatory security permission checked via policy.Require
	// before any setting value is read.
	Permission string
	// Kind selects the strict JSON value shape (Boolean, Quota, or Enum).
	Kind Kind
	// Ceiling enables monotonic hierarchical capping across ALL candidates,
	// INCLUDING settings.Definition.Default:
	//   - Boolean: logical AND across every layer (Default must be true).
	//   - Quota:   minimum across every layer (Default must be the true max).
	//   - Enum:    lowest index in ascending Options order.
	//
	// WARNING for developers and AI agents — do NOT misuse Ceiling: true:
	//   - Use Ceiling: true ONLY when lower layers may tighten further and must
	//     NEVER exceed a parent or system upper bound (e.g., commercial plan cap
	//     or kill-switch), with settings.Definition.Default set to the real
	//     domain/system maximum.
	//   - Do NOT enable Ceiling: true for adjustable management policies (e.g.,
	//     upload size 50 MiB, scan timeout 120s) whose Default is an everyday
	//     value — Default would permanently prevent admins/tenants from raising
	//     that policy above 50 MiB or 120s. Use regular platform/settings
	//     (Ceiling: false, DisallowUserLayer: true, domain-only Validate > 0)
	//     or PlanEvaluator instead.
	//   - Intrinsic domain validity ranges (e.g., percentage 0..100, TCP port
	//     0..65535) belong in settings.Definition.Validate or FeatureDefinition
	//     Min/Max, NOT in Ceiling.
	Ceiling bool
	// Options lists allowed enum strings in strictly ascending tier order when
	// Kind is Enum.
	Options []string
	// ScopeKinds optionally restricts evaluation to listed trusted scope kinds.
	// Empty permits any trusted kind; a nonempty slice acts as an allowlist.
	ScopeKinds []string
}
type Resolver interface {
	Resolve(context.Context, string) (settings.Result, error)
}
type Service struct {
	settings    Resolver
	authorizer  policy.Authorizer
	definitions map[string]Definition
}

func New(r Resolver, a policy.Authorizer, definitions map[string]Definition) (*Service, error) {
	if r == nil || a == nil {
		return nil, ErrInvalid
	}
	s := &Service{r, a, map[string]Definition{}}
	for key, d := range definitions {
		if key == "" || d.Setting == "" || d.Permission == "" || d.Kind != Boolean && d.Kind != Quota && d.Kind != Enum || d.Kind == Enum && len(d.Options) == 0 {
			return nil, ErrInvalid
		}
		seen := map[string]bool{}
		for _, v := range d.Options {
			if v == "" || seen[v] {
				return nil, ErrInvalid
			}
			seen[v] = true
		}
		d.Options = slices.Clone(d.Options)
		seen = map[string]bool{}
		for _, kind := range d.ScopeKinds {
			if strings.TrimSpace(kind) != kind || kind == "" || seen[kind] {
				return nil, ErrInvalid
			}
			seen[kind] = true
		}
		d.ScopeKinds = slices.Clone(d.ScopeKinds)
		s.definitions[key] = d
	}
	return s, nil
}

type Value struct {
	Boolean bool
	Quota   int64
	Enum    string
	Version uint64
}

func (s *Service) Evaluate(ctx context.Context, key string) (Value, error) {
	d, ok := s.definitions[key]
	if !ok {
		return Value{}, ErrInvalid
	}
	if err := policy.Require(ctx, s.authorizer, d.Permission, nil); err != nil {
		return Value{}, err
	}
	b, _ := scope.Current(ctx)
	if len(d.ScopeKinds) > 0 && !slices.Contains(d.ScopeKinds, b.Ref.Kind) {
		return Value{}, scope.ErrDenied
	}
	r, err := s.settings.Resolve(ctx, d.Setting)
	if err != nil {
		return Value{}, err
	}
	values := []json.RawMessage{r.Value}
	if d.Ceiling {
		values = r.Candidates
	}
	if len(values) == 0 {
		return Value{}, ErrInvalid
	}
	result := Value{Version: r.Version}
	for i, raw := range values {
		switch d.Kind {
		case Boolean:
			var v bool
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &v) != nil {
				return Value{}, ErrInvalid
			}
			if i == 0 {
				result.Boolean = v
			} else {
				result.Boolean = result.Boolean && v
			}
		case Quota:
			var v int64
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &v) != nil || v < 0 {
				return Value{}, ErrInvalid
			}
			if i == 0 || v < result.Quota {
				result.Quota = v
			}
		case Enum:
			var v string
			if json.Unmarshal(raw, &v) != nil || !slices.Contains(d.Options, v) {
				return Value{}, ErrInvalid
			}
			if i == 0 || slices.Index(d.Options, v) < slices.Index(d.Options, result.Enum) {
				result.Enum = v
			}
		}
	}
	return result, nil
}

// RequireScopedQuota enforces both an optional tenant-level commercial plan
// quota (planEval + planFeature) and an optional scoped hierarchical quota
// ceiling (scopedSvc + scopedCapFeature) against projectedUsage in one call.
func RequireScopedQuota(
	ctx context.Context,
	planEval *PlanEvaluator,
	planFeature string,
	scopedSvc *Service,
	scopedCapFeature string,
	projectedUsage int64,
) error {
	if ctx == nil || projectedUsage < 0 {
		return ErrInvalid
	}
	if planEval != nil && strings.TrimSpace(planFeature) != "" {
		if err := planEval.RequireQuota(ctx, planFeature, projectedUsage); err != nil {
			return err
		}
	}
	if scopedSvc != nil && strings.TrimSpace(scopedCapFeature) != "" {
		val, err := scopedSvc.Evaluate(ctx, scopedCapFeature)
		if err != nil {
			return err
		}
		if projectedUsage > val.Quota {
			return ErrQuotaExceeded
		}
	}
	return nil
}
