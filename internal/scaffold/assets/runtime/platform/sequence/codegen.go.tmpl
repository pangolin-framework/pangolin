package sequence

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// OverflowPolicy controls behavior when a fixed-width {seq:N} exceeds 10^N - 1.
type OverflowPolicy uint8

const (
	// OverflowWiden allows the numeric portion to widen beyond N digits (e.g. 9999 -> 10000).
	OverflowWiden OverflowPolicy = iota
	// OverflowReject returns ErrOverflow when a sequence exceeds 10^N - 1 so the caller's UOW rolls back.
	OverflowReject
)

// MaxCodeRules caps the number of static rules registered on one CodeGenerator.
const MaxCodeRules = 256

// MaxBatchSize caps the number of formatted codes allocated in one NextBatch call.
const MaxBatchSize int64 = 10000

var validRuleName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type tokenKind uint8

const (
	tokLiteral tokenKind = iota
	tokYYYY
	tokYY
	tokMM
	tokDD
	tokSeq
)

type templateToken struct {
	kind  tokenKind
	lit   string
	width int // 0 for unpadded {seq}, 1..18 for {seq:N}
}

type periodKind uint8

const (
	periodNone periodKind = iota
	periodYear
	periodMonth
	periodDay
)

type codeRule struct {
	name     string
	template string
	tokens   []templateToken
	period   periodKind
	seqWidth int
	maxValue int64 // 0 means unbounded (OverflowWiden or unpadded {seq})
	overflow OverflowPolicy
}

// RuleOption customizes a static CodeGenerator rule.
type RuleOption func(*codeRule)

// WithOverflow configures the overflow policy for a rule.
func WithOverflow(p OverflowPolicy) RuleOption {
	return func(r *codeRule) { r.overflow = p }
}

// TimezoneResolver resolves the *time.Location for the active request/tenant.
type TimezoneResolver func(ctx context.Context) *time.Location

// CodeOption customizes CodeGenerator.
type CodeOption func(*CodeGenerator)

// WithClock overrides the clock used by CodeGenerator.
func WithClock(c clock.Clock) CodeOption {
	return func(g *CodeGenerator) {
		if c != nil {
			g.clock = c
		}
	}
}

// WithTimezoneResolver overrides timezone resolution. By default CodeGenerator
// uses i18n.TimezoneFromContext(ctx) (or i18n.Manager.TenantTimezone if wired).
func WithTimezoneResolver(fn TimezoneResolver) CodeOption {
	return func(g *CodeGenerator) { g.tzResolver = fn }
}

// WithI18nManager wires platform/i18n.Manager so tenant timezones are resolved
// automatically when no request timezone is explicitly bound on ctx.
func WithI18nManager(mgr *i18n.Manager) CodeOption {
	return func(g *CodeGenerator) { g.i18nMgr = mgr }
}

// CodeGenerator formats declarative code templates such as "M-{yyyy}-{seq:4}"
// backed by an atomic Counter. Period keys are derived automatically from the
// finest date token using the tenant's timezone.
type CodeGenerator struct {
	counter    Counter
	clock      clock.Clock
	tzResolver TimezoneResolver
	i18nMgr    *i18n.Manager

	mu    sync.RWMutex
	rules map[string]*codeRule
}

func (g *CodeGenerator) now() time.Time { return clock.Effective(g.clock).Now().UTC() }

// NewCodeGenerator constructs a CodeGenerator backed by counter.
func NewCodeGenerator(counter Counter, opts ...CodeOption) (*CodeGenerator, error) {
	if counter == nil {
		return nil, fmt.Errorf("%w: nil counter", ErrInvalid)
	}
	g := &CodeGenerator{
		counter: counter,
		rules:   make(map[string]*codeRule),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	g.clock = clock.Effective(g.clock)
	return g, nil
}

// Define registers and statically validates a formatted sequence rule.
// Supported tokens: {yyyy}, {yy}, {MM}, {dd}, {seq}, {seq:N} (1 <= N <= 18).
// Anti-collision rule: {MM} requires {yyyy} or {yy}; {dd} requires {MM} and year.
func (g *CodeGenerator) Define(name, tmpl string, opts ...RuleOption) error {
	if g == nil {
		return ErrInvalid
	}
	name = strings.TrimSpace(name)
	if !validRuleName.MatchString(name) {
		return fmt.Errorf("%w: invalid rule name %q", ErrInvalid, name)
	}
	tokens, period, seqWidth, err := parseCodeTemplate(tmpl)
	if err != nil {
		return err
	}
	rule := &codeRule{
		name:     name,
		template: tmpl,
		tokens:   tokens,
		period:   period,
		seqWidth: seqWidth,
		overflow: OverflowWiden,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(rule)
		}
	}
	if rule.overflow == OverflowReject && seqWidth > 0 {
		maxVal, ok := pow10Minus1(seqWidth)
		if !ok {
			return fmt.Errorf("%w: sequence width %d overflows int64", ErrInvalid, seqWidth)
		}
		rule.maxValue = maxVal
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.rules[name]; exists {
		return fmt.Errorf("%w: duplicate rule %q", ErrInvalid, name)
	}
	if len(g.rules) >= MaxCodeRules {
		return fmt.Errorf("%w: rule limit %d exceeded", ErrInvalid, MaxCodeRules)
	}
	g.rules[name] = rule
	return nil
}

func pow10Minus1(width int) (int64, bool) {
	if width <= 0 || width > 18 {
		return 0, false
	}
	var acc int64 = 1
	for i := 0; i < width; i++ {
		if acc > math.MaxInt64/10 {
			return 0, false
		}
		acc *= 10
	}
	return acc - 1, true
}

func parseCodeTemplate(tmpl string) ([]templateToken, periodKind, int, error) {
	if tmpl == "" {
		return nil, periodNone, 0, fmt.Errorf("%w: empty template", ErrInvalid)
	}
	var tokens []templateToken
	var hasYear, hasMonth, hasDay bool
	seqCount := 0
	seqWidth := 0

	for i := 0; i < len(tmpl); {
		open := strings.IndexByte(tmpl[i:], '{')
		if open < 0 {
			rest := tmpl[i:]
			if strings.ContainsRune(rest, '}') {
				return nil, periodNone, 0, fmt.Errorf("%w: unmatched '}' in template %q", ErrInvalid, tmpl)
			}
			tokens = append(tokens, templateToken{kind: tokLiteral, lit: rest})
			break
		}
		if open > 0 {
			lit := tmpl[i : i+open]
			if strings.ContainsRune(lit, '}') {
				return nil, periodNone, 0, fmt.Errorf("%w: unmatched '}' in template %q", ErrInvalid, tmpl)
			}
			tokens = append(tokens, templateToken{kind: tokLiteral, lit: lit})
		}
		start := i + open + 1
		endRel := strings.IndexByte(tmpl[start:], '}')
		if endRel < 0 {
			return nil, periodNone, 0, fmt.Errorf("%w: unclosed '{' in template %q", ErrInvalid, tmpl)
		}
		raw := tmpl[start : start+endRel]
		switch {
		case raw == "yyyy":
			hasYear = true
			tokens = append(tokens, templateToken{kind: tokYYYY})
		case raw == "yy":
			hasYear = true
			tokens = append(tokens, templateToken{kind: tokYY})
		case raw == "MM":
			hasMonth = true
			tokens = append(tokens, templateToken{kind: tokMM})
		case raw == "dd":
			hasDay = true
			tokens = append(tokens, templateToken{kind: tokDD})
		case raw == "seq":
			seqCount++
			tokens = append(tokens, templateToken{kind: tokSeq, width: 0})
		case strings.HasPrefix(raw, "seq:"):
			wStr := strings.TrimPrefix(raw, "seq:")
			w, err := strconv.Atoi(wStr)
			if err != nil || w < 1 || w > 18 {
				return nil, periodNone, 0, fmt.Errorf("%w: invalid seq width %q (must be 1..18)", ErrInvalid, raw)
			}
			seqCount++
			seqWidth = w
			tokens = append(tokens, templateToken{kind: tokSeq, width: w})
		default:
			return nil, periodNone, 0, fmt.Errorf("%w: unsupported token {%s}", ErrInvalid, raw)
		}
		i = start + endRel + 1
	}

	if seqCount != 1 {
		return nil, periodNone, 0, fmt.Errorf("%w: template must contain exactly one {seq} or {seq:N} token", ErrInvalid)
	}
	if hasMonth && !hasYear {
		return nil, periodNone, 0, fmt.Errorf("%w: {MM} requires {yyyy} or {yy} to avoid cross-year collisions", ErrInvalid)
	}
	if hasDay && (!hasMonth || !hasYear) {
		return nil, periodNone, 0, fmt.Errorf("%w: {dd} requires {MM} and {yyyy}/{yy} to avoid cross-period collisions", ErrInvalid)
	}

	period := periodNone
	switch {
	case hasDay:
		period = periodDay
	case hasMonth:
		period = periodMonth
	case hasYear:
		period = periodYear
	}
	return tokens, period, seqWidth, nil
}

func (g *CodeGenerator) resolveTime(ctx context.Context) time.Time {
	now := g.now().UTC()
	var loc *time.Location
	if g.tzResolver != nil {
		loc = g.tzResolver(ctx)
	} else {
		loc = i18n.TimezoneFromContext(ctx)
		if (loc == nil || loc == time.UTC) && g.i18nMgr != nil {
			if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != "" {
				if tLoc, err := g.i18nMgr.ResolveTenantTimezone(ctx, b.Ref.TenantID); err == nil && tLoc != nil {
					loc = tLoc
				}
			}
		}
	}
	if loc == nil {
		loc = time.UTC
	}
	return now.In(loc)
}

func formatPeriodKey(t time.Time, p periodKind) string {
	switch p {
	case periodDay:
		return t.Format("2006-01-02")
	case periodMonth:
		return t.Format("2006-01")
	case periodYear:
		return t.Format("2006")
	default:
		return ""
	}
}

func renderCode(rule *codeRule, t time.Time, seq int64) string {
	var sb strings.Builder
	for _, tok := range rule.tokens {
		switch tok.kind {
		case tokLiteral:
			sb.WriteString(tok.lit)
		case tokYYYY:
			sb.WriteString(t.Format("2006"))
		case tokYY:
			sb.WriteString(t.Format("06"))
		case tokMM:
			sb.WriteString(t.Format("01"))
		case tokDD:
			sb.WriteString(t.Format("02"))
		case tokSeq:
			if tok.width > 0 {
				fmt.Fprintf(&sb, "%0*d", tok.width, seq)
			} else {
				sb.WriteString(strconv.FormatInt(seq, 10))
			}
		}
	}
	return sb.String()
}

// Next allocates and renders one code for the named rule inside the caller's UOW.
func (g *CodeGenerator) Next(ctx context.Context, name string) (string, error) {
	codes, err := g.NextBatch(ctx, name, 1)
	if err != nil {
		return "", err
	}
	return codes[0], nil
}

// NextBatch allocates and renders count consecutive codes for the named rule
// using a single point-in-time read in the tenant timezone.
func (g *CodeGenerator) NextBatch(ctx context.Context, name string, count int64) ([]string, error) {
	if g == nil || ctx == nil || count <= 0 || count > MaxBatchSize {
		return nil, ErrInvalid
	}
	g.mu.RLock()
	rule, ok := g.rules[strings.TrimSpace(name)]
	g.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown sequence rule %q", ErrNotFound, name)
	}

	nowLocal := g.resolveTime(ctx)
	periodKey := formatPeriodKey(nowLocal, rule.period)
	batch, err := g.counter.NextBatch(ctx, "code:"+rule.name, periodKey, count)
	if err != nil {
		return nil, err
	}
	if rule.overflow == OverflowReject && rule.maxValue > 0 && batch.End > rule.maxValue {
		return nil, fmt.Errorf("%w: rule %q sequence %d exceeds max %d", ErrOverflow, rule.name, batch.End, rule.maxValue)
	}
	out := make([]string, 0, count)
	for i := int64(0); i < count; i++ {
		out = append(out, renderCode(rule, nowLocal, batch.Start+i))
	}
	return out, nil
}
