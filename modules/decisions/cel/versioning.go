package cel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
)

// ProviderName is the registered decisions.Provider name for this CEL engine.
const ProviderName = "cel"

// RulesetKind selects which rule artifact is stored in a RulesetVersion.
type RulesetKind string

const (
	KindExpression    RulesetKind = "expression"
	KindDecisionTable RulesetKind = "decision_table"
	KindDecisionGraph RulesetKind = "decision_graph"
)

// RulesetSpec is the versioned, canonicalized rule artifact persisted by Store.
type RulesetSpec struct {
	Kind       RulesetKind        `json:"kind"`
	Expression string             `json:"expression,omitempty"`
	Table      *DecisionTableSpec `json:"table,omitempty"`
	Graph      *DecisionGraphSpec `json:"graph,omitempty"`
}

// RulesetVersion is one immutable saved version of a decision ruleset.
type RulesetVersion struct {
	TenantID     string      `json:"tenant_id"`
	DecisionName string      `json:"decision_name"`
	Version      int64       `json:"version"`
	SHA256       string      `json:"sha256"`
	Spec         RulesetSpec `json:"spec"`
	Published    bool        `json:"published"`
	CreatedBy    string      `json:"created_by,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
	PublishedAt  *time.Time  `json:"published_at,omitempty"`
}

// TestCase is a persisted test-gate fixture for a decision ruleset.
type TestCase struct {
	TenantID               string          `json:"tenant_id"`
	DecisionName           string          `json:"decision_name"`
	CaseID                 string          `json:"case_id"`
	Name                   string          `json:"name"`
	InputJSON              json.RawMessage `json:"input_json"`
	ExpectedOutputJSON     json.RawMessage `json:"expected_output_json,omitempty"`
	ExpectUndeterminedCode string          `json:"expect_undetermined_code,omitempty"`
	UpdatedAt              time.Time       `json:"updated_at"`
}

// TestCaseDiff describes one failing test case during Publish or Rollback.
type TestCaseDiff struct {
	CaseID   string `json:"case_id"`
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Reason   string `json:"reason"`
}

// TestGateError blocks Publish or Rollback when one or more test cases fail.
type TestGateError struct {
	DecisionName string         `json:"decision_name"`
	Version      int64          `json:"version"`
	Diffs        []TestCaseDiff `json:"diffs"`
}

func (e *TestGateError) Error() string {
	return fmt.Sprintf("%s: %s v%d failed %d test case(s)", ErrTestGateFailed, e.DecisionName, e.Version, len(e.Diffs))
}

func (e *TestGateError) Unwrap() error { return ErrTestGateFailed }

// Store persists immutable RulesetVersions and TestCases per tenant.
type Store interface {
	InsertVersion(ctx context.Context, v RulesetVersion) error
	GetVersion(ctx context.Context, tenantID, decisionName string, version int64) (RulesetVersion, bool, error)
	GetPublishedVersion(ctx context.Context, tenantID, decisionName string) (RulesetVersion, bool, error)
	MaxVersion(ctx context.Context, tenantID, decisionName string) (int64, error)
	SetPublished(ctx context.Context, tenantID, decisionName string, version int64, publishedAt time.Time) error

	UpsertTestCase(ctx context.Context, tc TestCase) error
	DeleteTestCase(ctx context.Context, tenantID, decisionName, caseID string) error
	ListTestCases(ctx context.Context, tenantID, decisionName string) ([]TestCase, error)
}

// MemoryStore is a concurrency-safe in-memory Store.
type MemoryStore struct {
	mu       sync.RWMutex
	versions map[string][]RulesetVersion
	cases    map[string]map[string]TestCase
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		versions: map[string][]RulesetVersion{},
		cases:    map[string]map[string]TestCase{},
	}
}

func rsKey(tenant, name string) string { return tenant + "\x00" + name }

func (m *MemoryStore) InsertVersion(_ context.Context, v RulesetVersion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := rsKey(v.TenantID, v.DecisionName)
	for _, ex := range m.versions[k] {
		if ex.Version == v.Version {
			return ErrConflict
		}
	}
	m.versions[k] = append(m.versions[k], v)
	return nil
}

func (m *MemoryStore) GetVersion(_ context.Context, tenantID, decisionName string, version int64) (RulesetVersion, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.versions[rsKey(tenantID, decisionName)] {
		if v.Version == version {
			return v, true, nil
		}
	}
	return RulesetVersion{}, false, nil
}

func (m *MemoryStore) GetPublishedVersion(_ context.Context, tenantID, decisionName string) (RulesetVersion, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.versions[rsKey(tenantID, decisionName)] {
		if v.Published {
			return v, true, nil
		}
	}
	return RulesetVersion{}, false, nil
}

func (m *MemoryStore) MaxVersion(_ context.Context, tenantID, decisionName string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var mx int64
	for _, v := range m.versions[rsKey(tenantID, decisionName)] {
		if v.Version > mx {
			mx = v.Version
		}
	}
	return mx, nil
}

func (m *MemoryStore) SetPublished(_ context.Context, tenantID, decisionName string, version int64, publishedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := rsKey(tenantID, decisionName)
	list := m.versions[k]
	found := false
	for i := range list {
		if list[i].Version == version {
			t := publishedAt.UTC()
			list[i].Published = true
			list[i].PublishedAt = &t
			found = true
		} else {
			list[i].Published = false
		}
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

func (m *MemoryStore) UpsertTestCase(_ context.Context, tc TestCase) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := rsKey(tc.TenantID, tc.DecisionName)
	if m.cases[k] == nil {
		m.cases[k] = map[string]TestCase{}
	}
	m.cases[k][tc.CaseID] = tc
	return nil
}

func (m *MemoryStore) DeleteTestCase(_ context.Context, tenantID, decisionName, caseID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := rsKey(tenantID, decisionName)
	delete(m.cases[k], caseID)
	return nil
}

func (m *MemoryStore) ListTestCases(_ context.Context, tenantID, decisionName string) ([]TestCase, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.cases[rsKey(tenantID, decisionName)]
	out := make([]TestCase, 0, len(src))
	for _, tc := range src {
		out = append(out, tc)
	}
	slices.SortFunc(out, func(a, b TestCase) int {
		if a.CaseID < b.CaseID {
			return -1
		}
		if a.CaseID > b.CaseID {
			return 1
		}
		return 0
	})
	return out, nil
}

var _ Store = (*MemoryStore)(nil)

// Manager manages draft compilation, canonical SHA-256 hashing, test-case
// gating on Publish and Rollback, and implements both decisions.Provider and
// decisions.VersionSource.
type Manager struct {
	store   Store
	clock   clock.Clock
	limits  CostLimits
	subEval SubDecisionEvaluator
}

func NewManager(store Store, clk clock.Clock, limits CostLimits, subEval SubDecisionEvaluator) (*Manager, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	return &Manager{
		store:   store,
		clock:   clock.Effective(clk),
		limits:  limits.normalized(),
		subEval: subEval,
	}, nil
}

func (m *Manager) Name() string { return ProviderName }
func (m *Manager) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsDynamic: true}
}
func (m *Manager) ValidateDeclaration(decisions.Declaration) error { return nil }

// LookupPublished implements decisions.VersionSource.
func (m *Manager) LookupPublished(ctx context.Context, tenantID, decisionName string) (decisions.PublishedVersion, bool, error) {
	rv, ok, err := m.store.GetPublishedVersion(ctx, tenantID, decisionName)
	if err != nil || !ok {
		return decisions.PublishedVersion{}, false, err
	}
	raw, err := json.Marshal(rv.Spec)
	if err != nil {
		return decisions.PublishedVersion{}, false, err
	}
	sha := rv.SHA256
	if len(sha) > 12 {
		sha = sha[:12]
	}
	return decisions.PublishedVersion{
		Provider:     ProviderName,
		ModelVersion: fmt.Sprintf("v%d:%s", rv.Version, sha),
		Payload:      raw,
	}, true, nil
}

// SaveDraft validates, statically type-checks, canonicalizes, hashes, and
// stores a new immutable draft version.
func (m *Manager) SaveDraft(ctx context.Context, tenantID, decisionName string, inputSchema map[string]any, spec RulesetSpec, createdBy string) (RulesetVersion, error) {
	if !decisions.ValidDottedName(decisionName) || tenantID == "" {
		return RulesetVersion{}, ErrInvalid
	}
	env, err := EnvFromJSONSchema(inputSchema)
	if err != nil {
		return RulesetVersion{}, err
	}
	if _, err := m.compileSpec(spec, env); err != nil {
		return RulesetVersion{}, err
	}
	canon, err := canonicalSpecBytes(spec)
	if err != nil {
		return RulesetVersion{}, err
	}
	sum := sha256.Sum256(canon)
	maxV, err := m.store.MaxVersion(ctx, tenantID, decisionName)
	if err != nil {
		return RulesetVersion{}, err
	}
	rv := RulesetVersion{
		TenantID:     tenantID,
		DecisionName: decisionName,
		Version:      maxV + 1,
		SHA256:       hex.EncodeToString(sum[:]),
		Spec:         spec,
		CreatedBy:    createdBy,
		CreatedAt:    m.clock.Now().UTC(),
	}
	if err := m.store.InsertVersion(ctx, rv); err != nil {
		return RulesetVersion{}, err
	}
	return rv, nil
}

func (m *Manager) UpsertTestCase(ctx context.Context, tc TestCase) error {
	if tc.TenantID == "" || !decisions.ValidDottedName(tc.DecisionName) || tc.CaseID == "" {
		return ErrInvalid
	}
	tc.UpdatedAt = m.clock.Now().UTC()
	return m.store.UpsertTestCase(ctx, tc)
}

func (m *Manager) DeleteTestCase(ctx context.Context, tenantID, decisionName, caseID string) error {
	return m.store.DeleteTestCase(ctx, tenantID, decisionName, caseID)
}

func (m *Manager) ListTestCases(ctx context.Context, tenantID, decisionName string) ([]TestCase, error) {
	return m.store.ListTestCases(ctx, tenantID, decisionName)
}

// RunTests evaluates every persisted test case against the specified version.
func (m *Manager) RunTests(ctx context.Context, tenantID, decisionName string, version int64, inputSchema map[string]any) ([]TestCaseDiff, error) {
	rv, ok, err := m.store.GetVersion(ctx, tenantID, decisionName, version)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	env, err := EnvFromJSONSchema(inputSchema)
	if err != nil {
		return nil, err
	}
	compiled, err := m.compileSpec(rv.Spec, env)
	if err != nil {
		return nil, err
	}
	cases, err := m.store.ListTestCases(ctx, tenantID, decisionName)
	if err != nil {
		return nil, err
	}
	var diffs []TestCaseDiff
	for _, tc := range cases {
		vars, err := DecodeInputJSON(tc.InputJSON, env)
		if err != nil {
			diffs = append(diffs, TestCaseDiff{CaseID: tc.CaseID, Name: tc.Name, Expected: "valid input", Actual: err.Error(), Reason: "invalid test input"})
			continue
		}
		out, uErr := compiled.eval(ctx, vars, m.subEval)
		if tc.ExpectUndeterminedCode != "" {
			if uErr == nil || uErr.Code != decisions.UndeterminedCode(tc.ExpectUndeterminedCode) {
				actual := "determined"
				if uErr != nil {
					actual = string(uErr.Code)
				}
				diffs = append(diffs, TestCaseDiff{CaseID: tc.CaseID, Name: tc.Name, Expected: tc.ExpectUndeterminedCode, Actual: actual, Reason: "undetermined code mismatch"})
			}
			continue
		}
		if uErr != nil {
			diffs = append(diffs, TestCaseDiff{CaseID: tc.CaseID, Name: tc.Name, Expected: string(tc.ExpectedOutputJSON), Actual: uErr.Error(), Reason: "unexpected undetermined"})
			continue
		}
		gotCanon, _ := jsonschema.CanonicalJSON(out)
		var expAny any
		if err := json.Unmarshal(tc.ExpectedOutputJSON, &expAny); err != nil {
			diffs = append(diffs, TestCaseDiff{CaseID: tc.CaseID, Name: tc.Name, Expected: string(tc.ExpectedOutputJSON), Actual: string(gotCanon), Reason: "invalid expected JSON"})
			continue
		}
		expCanon, _ := jsonschema.CanonicalJSON(expAny)
		if string(gotCanon) != string(expCanon) {
			diffs = append(diffs, TestCaseDiff{CaseID: tc.CaseID, Name: tc.Name, Expected: string(expCanon), Actual: string(gotCanon), Reason: "output mismatch"})
		}
	}
	return diffs, nil
}

// Publish runs ALL persisted test cases before promoting version to published.
func (m *Manager) Publish(ctx context.Context, tenantID, decisionName string, version int64, inputSchema map[string]any) (RulesetVersion, error) {
	diffs, err := m.RunTests(ctx, tenantID, decisionName, version, inputSchema)
	if err != nil {
		return RulesetVersion{}, err
	}
	if len(diffs) > 0 {
		return RulesetVersion{}, &TestGateError{DecisionName: decisionName, Version: version, Diffs: diffs}
	}
	now := m.clock.Now().UTC()
	if err := m.store.SetPublished(ctx, tenantID, decisionName, version, now); err != nil {
		return RulesetVersion{}, err
	}
	rv, _, err := m.store.GetVersion(ctx, tenantID, decisionName, version)
	return rv, err
}

// Rollback promotes an older immutable version ONLY after passing the current
// test-case gate.
func (m *Manager) Rollback(ctx context.Context, tenantID, decisionName string, targetVersion int64, inputSchema map[string]any) (RulesetVersion, error) {
	return m.Publish(ctx, tenantID, decisionName, targetVersion, inputSchema)
}

// Evaluate implements decisions.Provider.
func (m *Manager) Evaluate(ctx context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	if len(req.VersionPayload) == 0 {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeModelNotFound, Message: "missing ruleset payload"}}
	}
	var spec RulesetSpec
	if err := json.Unmarshal(req.VersionPayload, &spec); err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	env, err := EnvFromJSONSchema(req.InputSchema)
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error(), Cause: err}}
	}
	compiled, err := m.compileSpec(spec, env)
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	vars, err := DecodeInputJSON(req.InputJSON, env)
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error(), Cause: err}}
	}
	val, uErr := compiled.eval(ctx, vars, m.subEval)
	if uErr != nil {
		return decisions.EvalResponse{Undetermined: uErr}
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	return decisions.EvalResponse{ValueJSON: raw, ModelVersion: req.ModelVersion}
}

type compiledRuleset struct {
	kind  RulesetKind
	prog  *Program
	table *CompiledTable
	graph *CompiledGraph
}

func (m *Manager) compileSpec(spec RulesetSpec, env *TypeEnv) (*compiledRuleset, error) {
	switch spec.Kind {
	case KindExpression:
		prog, err := Compile(spec.Expression, CompileOptions{Env: env, Limits: m.limits})
		if err != nil {
			return nil, err
		}
		return &compiledRuleset{kind: KindExpression, prog: prog}, nil
	case KindDecisionTable:
		if spec.Table == nil {
			return nil, ErrInvalid
		}
		tbl, err := CompileDecisionTable(*spec.Table, env)
		if err != nil {
			return nil, err
		}
		return &compiledRuleset{kind: KindDecisionTable, table: tbl}, nil
	case KindDecisionGraph:
		if spec.Graph == nil {
			return nil, ErrInvalid
		}
		g, err := CompileDecisionGraph(*spec.Graph, env, m.limits)
		if err != nil {
			return nil, err
		}
		return &compiledRuleset{kind: KindDecisionGraph, graph: g}, nil
	default:
		return nil, fmt.Errorf("%w: unknown ruleset kind %q", ErrInvalid, spec.Kind)
	}
}

func (cr *compiledRuleset) eval(ctx context.Context, vars map[string]any, subEval SubDecisionEvaluator) (any, *decisions.UndeterminedReason) {
	switch cr.kind {
	case KindExpression:
		val, err := cr.prog.Eval(ctx, vars)
		if err != nil {
			return nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: err.Error(), Cause: err}
		}
		return val, nil
	case KindDecisionTable:
		val, matched, err := cr.table.Eval(ctx, vars)
		if err != nil {
			return nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: err.Error(), Cause: err}
		}
		if !matched {
			return nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: "no decision table rule matched"}
		}
		return val, nil
	case KindDecisionGraph:
		val, err := cr.graph.Eval(ctx, vars, subEval)
		if err != nil {
			return nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: err.Error(), Cause: err}
		}
		return val, nil
	}
	return nil, &decisions.UndeterminedReason{Code: decisions.CodeGeneral, Message: "invalid ruleset"}
}

func canonicalSpecBytes(spec RulesetSpec) ([]byte, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	return jsonschema.CanonicalJSON(generic)
}

var (
	_ decisions.Provider      = (*Manager)(nil)
	_ decisions.VersionSource = (*Manager)(nil)
)
