package decisions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/uid"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Config configures a decisions.Service.
type Config struct {
	Clock            clock.Clock
	UID              uid.Generator
	LogStore         LogStore
	AsyncLogs        *AsyncLogWriter
	UOWManager       uow.UnitOfWorkManager
	ModelResolver    ModelResolver
	VersionSource    VersionSource
	DefaultLogPolicy LogPolicy
	DefaultTimeout   time.Duration
	MaxDepth         int
	OnLogError       func(error)
}

// Service manages decision declarations, provider registration, startup
// integrity validation, multi-tenant evaluation, and deadlock-free logging.
type Service struct {
	cfg       Config
	mu        sync.RWMutex
	decls     map[string]Declaration
	providers map[string]Provider
}

// NewService validates cfg and creates a new decisions Service.
func NewService(cfg Config) (*Service, error) {
	if !cfg.DefaultLogPolicy.Valid() {
		return nil, fmt.Errorf("%w: invalid default log policy %q", ErrInvalid, cfg.DefaultLogPolicy)
	}
	if cfg.DefaultLogPolicy == "" {
		cfg.DefaultLogPolicy = LogAll
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = DefaultEvalTimeout
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = DefaultMaxDepth
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Service{
		cfg:       cfg,
		decls:     map[string]Declaration{},
		providers: map[string]Provider{},
	}, nil
}

// RegisterProvider registers a named decision Provider.
func (s *Service) RegisterProvider(p Provider) error {
	if s == nil || p == nil || strings.TrimSpace(p.Name()) == "" {
		return ErrInvalid
	}
	name := strings.TrimSpace(p.Name())
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.providers[name]; dup {
		return fmt.Errorf("%w: duplicate provider %q", ErrConflict, name)
	}
	s.providers[name] = p
	return nil
}

// Register registers a Declaration on the service.
func (s *Service) Register(decl Declaration) error {
	if s == nil {
		return ErrInvalid
	}
	if err := validateDeclarationShape(decl); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.decls[decl.Name]; dup {
		return fmt.Errorf("%w: duplicate decision %q", ErrConflict, decl.Name)
	}
	s.decls[decl.Name] = cloneDeclaration(decl)
	return nil
}

// RegisterSpec registers a typed Spec[In, Out] on the service.
func RegisterSpec[In, Out any](s *Service, spec Spec[In, Out]) error {
	return s.Register(spec.decl)
}

// Declaration looks up a registered Declaration copy by name.
func (s *Service) Declaration(name string) (Declaration, bool) {
	if s == nil {
		return Declaration{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.decls[name]
	if !ok {
		return Declaration{}, false
	}
	return cloneDeclaration(d), true
}

// Validate performs startup integrity verification across ALL registered
// declarations, aggregating every provider/capability/schema mismatch.
func (s *Service) Validate() error {
	if s == nil {
		return ErrInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var errs []error
	for name, d := range s.decls {
		if d.Provider == "" {
			if d.Fallback == nil && s.cfg.ModelResolver == nil && s.cfg.VersionSource == nil {
				errs = append(errs, fmt.Errorf("%w: decision %q has no provider, version source, resolver, or fallback", ErrInvalid, name))
			}
			continue
		}
		p, ok := s.providers[d.Provider]
		if !ok {
			errs = append(errs, fmt.Errorf("%w: decision %q references unknown provider %q", ErrInvalid, name, d.Provider))
			continue
		}
		caps := p.Capabilities()
		if d.RequireBatch && !caps.SupportsBatch {
			errs = append(errs, fmt.Errorf("%w: decision %q requires batch capability on provider %q", ErrInvalid, name, d.Provider))
		}
		if d.RequireBinary && !caps.SupportsBinary {
			errs = append(errs, fmt.Errorf("%w: decision %q requires binary capability on provider %q", ErrInvalid, name, d.Provider))
		}
		if err := p.ValidateDeclaration(cloneDeclaration(d)); err != nil {
			errs = append(errs, fmt.Errorf("decision %q provider %q: %w", name, d.Provider, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) newDecisionID() string {
	if s.cfg.UID != nil {
		if id, err := s.cfg.UID.NewUUID(); err == nil {
			return "dec_" + id.String()
		}
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "dec_" + hex.EncodeToString(b[:])
}

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func effectiveTimeout(ctx context.Context, decl Declaration, opts EvalOptions, def time.Duration) (time.Duration, time.Time) {
	t := def
	if decl.Timeout > 0 {
		t = decl.Timeout
	}
	if opts.Timeout > 0 {
		t = opts.Timeout
	}
	var deadline time.Time
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	if fdl, ok := CurrentDeadline(ctx); ok && (deadline.IsZero() || fdl.Before(deadline)) {
		deadline = fdl
	}
	return t, deadline
}

// Evaluate executes a strongly typed decision and enforces three-state semantics.
func Evaluate[In, Out any](ctx context.Context, s *Service, spec Spec[In, Out], input In, opts ...EvalOptions) Result[Out] {
	var opt EvalOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if s == nil {
		return Result[Out]{Undetermined: &UndeterminedReason{Code: CodeProviderUnavailable, Message: "nil decisions service"}}
	}
	start := s.now()
	rawIn, err := json.Marshal(input)
	if err != nil {
		return Result[Out]{
			DecisionID:   s.newDecisionID(),
			Undetermined: &UndeterminedReason{Code: CodeInvalidInput, Message: err.Error(), Cause: err},
			Duration:     s.now().Sub(start),
		}
	}
	// Preserve struct-tag redaction metadata by redacting the Go value directly when logging.
	redactedIn, _ := RedactValue(input, append(append([]string(nil), spec.decl.SensitiveFields...), opt.SensitiveFields...))
	redactedInJSON, _ := json.Marshal(redactedIn)

	rawRes := s.evalInternal(ctx, spec.decl.Name, spec.decl, rawIn, redactedInJSON, opt)
	res := Result[Out]{
		DecisionID:       rawRes.DecisionID,
		ParentDecisionID: rawRes.ParentDecisionID,
		Provider:         rawRes.Provider,
		ModelVersion:     rawRes.ModelVersion,
		ResolutionSource: rawRes.ResolutionSource,
		Confidence:       rawRes.Confidence,
		Duration:         rawRes.Duration,
	}
	if rawRes.Undetermined != nil || !rawRes.Determined {
		res.Undetermined = rawRes.Undetermined
		if res.Undetermined == nil {
			res.Undetermined = &UndeterminedReason{Code: CodeGeneral, Message: "undetermined decision"}
		}
		return res
	}
	var out Out
	if err := json.Unmarshal(rawRes.ValueJSON, &out); err != nil {
		res.Undetermined = &UndeterminedReason{Code: CodeTypeMismatch, Message: err.Error(), Cause: err}
		return res
	}
	res.Determined = true
	res.Value = out
	return res
}

// EvaluateBatch evaluates multiple typed inputs, using BatchProvider when
// supported and falling back to per-item Evaluate otherwise.
func EvaluateBatch[In, Out any](ctx context.Context, s *Service, spec Spec[In, Out], inputs []In, opts ...EvalOptions) []Result[Out] {
	results := make([]Result[Out], len(inputs))
	if len(inputs) == 0 {
		return results
	}
	var opt EvalOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if s == nil {
		for i := range results {
			results[i] = Result[Out]{Undetermined: &UndeterminedReason{Code: CodeProviderUnavailable, Message: "nil decisions service"}}
		}
		return results
	}
	decl := spec.decl
	if reg, ok := s.Declaration(spec.decl.Name); ok {
		decl = reg
	}
	tenantID := ""
	if b, ok := scope.Current(ctx); ok {
		tenantID = b.Ref.TenantID
	}
	p, modelVer, payload, source, uReason := s.resolveProvider(ctx, tenantID, decl, opt)
	if uReason == nil {
		if bp, ok := p.(BatchProvider); ok && p.Capabilities().SupportsBatch {
			start := s.now()
			timeout, existingDL := effectiveTimeout(ctx, decl, opt, s.cfg.DefaultTimeout)
			evalCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			dl, _ := evalCtx.Deadline()
			if !existingDL.IsZero() && existingDL.Before(dl) {
				var dlCancel context.CancelFunc
				evalCtx, dlCancel = context.WithDeadline(evalCtx, existingDL)
				defer dlCancel()
				dl = existingDL
			}
			sensFields := append(append([]string(nil), decl.SensitiveFields...), opt.SensitiveFields...)
			redactItem := func(in In) json.RawMessage {
				ri, _ := RedactValue(in, sensFields)
				b, _ := json.Marshal(ri)
				return b
			}
			evalCtx, parentID, frameErr := pushCallFrame(evalCtx, decl.Name, s.newDecisionID(), s.cfg.MaxDepth, dl)
			if frameErr != nil {
				for i, in := range inputs {
					raw := s.finishAndLog(ctx, decl, opt, RawResult{
						DecisionID:       s.newDecisionID(),
						ParentDecisionID: parentID,
						Undetermined:     &UndeterminedReason{Code: CodeProviderFatal, Message: frameErr.Error(), Cause: frameErr},
						Duration:         s.now().Sub(start),
					}, redactItem(in))
					results[i] = decodeTypedResult[Out](raw)
				}
				return results
			}
			if err := evalCtx.Err(); err != nil {
				for i, in := range inputs {
					raw := s.finishAndLog(ctx, decl, opt, RawResult{
						DecisionID:       s.newDecisionID(),
						ParentDecisionID: parentID,
						Undetermined:     &UndeterminedReason{Code: CodeTimeout, Message: err.Error(), Cause: err},
						Duration:         s.now().Sub(start),
					}, redactItem(in))
					results[i] = decodeTypedResult[Out](raw)
				}
				return results
			}
			validReqs := make([]EvalRequest, 0, len(inputs))
			origIdx := make([]int, 0, len(inputs))
			validIDs := make([]string, 0, len(inputs))
			validRedIns := make([]json.RawMessage, 0, len(inputs))
			for i, in := range inputs {
				redIn := redactItem(in)
				id := s.newDecisionID()
				rawIn, merr := json.Marshal(in)
				if merr != nil {
					raw := s.finishAndLog(ctx, decl, opt, RawResult{
						DecisionID:       id,
						ParentDecisionID: parentID,
						Undetermined:     &UndeterminedReason{Code: CodeInvalidInput, Message: merr.Error(), Cause: merr},
						Duration:         s.now().Sub(start),
					}, redIn)
					results[i] = decodeTypedResult[Out](raw)
					continue
				}
				if verr := jsonschema.ValidateOutput(jsonschema.Compiled{MCP: decl.InputSchema}, rawIn); verr != nil {
					code := CodeInvalidInput
					if errors.Is(verr, jsonschema.ErrMalformedJSON) {
						code = CodeParseError
					}
					raw := s.finishAndLog(ctx, decl, opt, RawResult{
						DecisionID:       id,
						ParentDecisionID: parentID,
						Undetermined:     &UndeterminedReason{Code: code, Message: verr.Error(), Cause: verr},
						Duration:         s.now().Sub(start),
					}, redIn)
					results[i] = decodeTypedResult[Out](raw)
					continue
				}
				origIdx = append(origIdx, i)
				validIDs = append(validIDs, id)
				validRedIns = append(validRedIns, redIn)
				validReqs = append(validReqs, EvalRequest{
					DecisionID:       id,
					ParentDecisionID: parentID,
					DecisionName:     decl.Name,
					TenantID:         tenantID,
					ModelVersion:     modelVer,
					VersionPayload:   payload,
					InputJSON:        rawIn,
					InputSchema:      decl.InputSchema,
					OutputSchema:     decl.OutputSchema,
					Attachments:      opt.Attachments,
					Deadline:         dl,
				})
			}
			if len(validReqs) == 0 {
				return results
			}
			resps := bp.EvaluateBatch(evalCtx, validReqs)
			for j, idx := range origIdx {
				var resp EvalResponse
				if j < len(resps) {
					resp = resps[j]
				} else {
					resp = EvalResponse{Undetermined: &UndeterminedReason{Code: CodeProviderFatal, Message: "batch response truncated"}}
				}
				itemVer := modelVer
				if resp.ModelVersion != "" {
					itemVer = resp.ModelVersion
				}
				if errors.Is(evalCtx.Err(), context.DeadlineExceeded) && resp.Undetermined == nil {
					resp.Undetermined = &UndeterminedReason{Code: CodeTimeout, Message: "decision timed out", Cause: evalCtx.Err()}
				}
				raw := s.finalizeResponse(ctx, decl, opt, validIDs[j], parentID, p.Name(), itemVer, source, validRedIns[j], resp, start)
				results[idx] = decodeTypedResult[Out](raw)
			}
			return results
		}
	}
	for i, in := range inputs {
		results[i] = Evaluate[In, Out](ctx, s, spec, in, opt)
	}
	return results
}

func decodeTypedResult[Out any](raw RawResult) Result[Out] {
	res := Result[Out]{
		DecisionID:       raw.DecisionID,
		ParentDecisionID: raw.ParentDecisionID,
		Provider:         raw.Provider,
		ModelVersion:     raw.ModelVersion,
		ResolutionSource: raw.ResolutionSource,
		Confidence:       raw.Confidence,
		Duration:         raw.Duration,
	}
	if raw.Undetermined != nil || !raw.Determined {
		res.Undetermined = raw.Undetermined
		if res.Undetermined == nil {
			res.Undetermined = &UndeterminedReason{Code: CodeGeneral, Message: "undetermined decision"}
		}
		return res
	}
	var out Out
	if err := json.Unmarshal(raw.ValueJSON, &out); err != nil {
		res.Undetermined = &UndeterminedReason{Code: CodeTypeMismatch, Message: err.Error(), Cause: err}
		return res
	}
	res.Determined = true
	res.Value = out
	return res
}

// EvaluateDynamic evaluates a registered decision by name using JSON input.
func (s *Service) EvaluateDynamic(ctx context.Context, name string, inputJSON json.RawMessage, opts ...EvalOptions) RawResult {
	var opt EvalOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if s == nil {
		return RawResult{Undetermined: &UndeterminedReason{Code: CodeProviderUnavailable, Message: "nil decisions service"}}
	}
	decl, ok := s.Declaration(name)
	if !ok {
		return RawResult{
			DecisionID:   s.newDecisionID(),
			Undetermined: &UndeterminedReason{Code: CodeModelNotFound, Message: "unregistered decision " + name},
		}
	}
	redIn := redactDeclared(inputJSON, decl.inputType, append(append([]string(nil), decl.SensitiveFields...), opt.SensitiveFields...))
	return s.evalInternal(ctx, name, decl, inputJSON, redIn, opt)
}

func (s *Service) resolveProvider(ctx context.Context, tenantID string, decl Declaration, opt EvalOptions) (Provider, string, json.RawMessage, ResolutionSource, *UndeterminedReason) {
	s.mu.RLock()
	getProv := func(name string) (Provider, bool) {
		p, ok := s.providers[name]
		return p, ok
	}
	s.mu.RUnlock()

	if opt.ProviderOverride != "" {
		p, ok := getProv(opt.ProviderOverride)
		if !ok {
			return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: "provider not found: " + opt.ProviderOverride}
		}
		return p, opt.ModelVersionOverride, nil, SourceModelResolver, nil
	}
	if s.cfg.ModelResolver != nil {
		sel, ok, err := s.cfg.ModelResolver.ResolveModel(ctx, tenantID, decl.Name)
		if err != nil {
			return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: err.Error(), Cause: err}
		}
		if ok {
			pName := sel.Provider
			if pName == "" {
				pName = decl.Provider
			}
			p, exists := getProv(pName)
			if !exists {
				return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: "resolved provider not found: " + pName}
			}
			ver := sel.ModelVersion
			if opt.ModelVersionOverride != "" {
				ver = opt.ModelVersionOverride
			}
			return p, ver, sel.Payload, SourceModelResolver, nil
		}
	}
	if s.cfg.VersionSource != nil {
		var (
			pv     PublishedVersion
			ok     bool
			source ResolutionSource
			vsErr  error
		)
		lookup := func(rCtx context.Context) error {
			if tenantID != "" && tenantID != HostTenantID {
				p, found, err := s.cfg.VersionSource.LookupPublished(rCtx, tenantID, decl.Name)
				if err != nil {
					vsErr = err
					return err
				}
				if found {
					pv = p
					ok = true
					source = SourceTenantPublished
					return nil
				}
			}
			p, found, err := s.cfg.VersionSource.LookupPublished(rCtx, HostTenantID, decl.Name)
			if err != nil {
				vsErr = err
				return err
			}
			if found {
				pv = p
				ok = true
				source = SourceHostPublished
			}
			return nil
		}
		_, inUOW := uow.Current(ctx)
		_, hasScope := scope.Current(ctx)
		if !inUOW && s.cfg.UOWManager != nil && hasScope {
			if err := s.cfg.UOWManager.Within(ctx, uow.Options{Mode: uow.ReadOnly}, lookup); err != nil {
				if vsErr != nil {
					err = vsErr
				}
				return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: err.Error(), Cause: err}
			}
		} else if err := lookup(ctx); err != nil {
			return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: err.Error(), Cause: err}
		}
		if ok {
			pName := pv.Provider
			if pName == "" {
				pName = decl.Provider
			}
			p, exists := getProv(pName)
			if !exists {
				prefix := "published provider not found: "
				if source == SourceHostPublished {
					prefix = "host published provider not found: "
				}
				return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: prefix + pName}
			}
			return p, pv.ModelVersion, pv.Payload, source, nil
		}
	}
	if decl.Fallback != nil {
		return nil, "fallback", nil, SourceCodeFallback, nil
	}
	if decl.Provider != "" {
		p, exists := getProv(decl.Provider)
		if !exists {
			return nil, "", nil, "", &UndeterminedReason{Code: CodeProviderUnavailable, Message: "default provider not found: " + decl.Provider}
		}
		return p, opt.ModelVersionOverride, nil, SourceCodeFallback, nil
	}
	return nil, "", nil, "", &UndeterminedReason{Code: CodeModelNotFound, Message: "no active version or fallback for " + decl.Name}
}

func (s *Service) evalInternal(ctx context.Context, name string, fallbackDecl Declaration, inputJSON, redactedInput json.RawMessage, opt EvalOptions) RawResult {
	start := s.now()
	decisionID := s.newDecisionID()
	if ctx == nil {
		return RawResult{DecisionID: decisionID, Undetermined: &UndeterminedReason{Code: CodeGeneral, Message: "nil context"}}
	}
	decl := fallbackDecl
	if reg, ok := s.Declaration(name); ok {
		decl = reg
	}
	timeout, existingDL := effectiveTimeout(ctx, decl, opt, s.cfg.DefaultTimeout)
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dl, _ := evalCtx.Deadline()
	if !existingDL.IsZero() && existingDL.Before(dl) {
		var dlCancel context.CancelFunc
		evalCtx, dlCancel = context.WithDeadline(evalCtx, existingDL)
		defer dlCancel()
		dl = existingDL
	}
	evalCtx, parentID, frameErr := pushCallFrame(evalCtx, decl.Name, decisionID, s.cfg.MaxDepth, dl)
	if frameErr != nil {
		return s.finishAndLog(ctx, decl, opt, RawResult{
			DecisionID:       decisionID,
			ParentDecisionID: parentID,
			Undetermined:     &UndeterminedReason{Code: CodeProviderFatal, Message: frameErr.Error(), Cause: frameErr},
			Duration:         s.now().Sub(start),
		}, redactedInput)
	}
	if err := evalCtx.Err(); err != nil {
		return s.finishAndLog(ctx, decl, opt, RawResult{
			DecisionID:       decisionID,
			ParentDecisionID: parentID,
			Undetermined:     &UndeterminedReason{Code: CodeTimeout, Message: err.Error(), Cause: err},
			Duration:         s.now().Sub(start),
		}, redactedInput)
	}
	if err := jsonschema.ValidateOutput(jsonschema.Compiled{MCP: decl.InputSchema}, inputJSON); err != nil {
		code := CodeInvalidInput
		if errors.Is(err, jsonschema.ErrMalformedJSON) {
			code = CodeParseError
		}
		return s.finishAndLog(ctx, decl, opt, RawResult{
			DecisionID:       decisionID,
			ParentDecisionID: parentID,
			Undetermined:     &UndeterminedReason{Code: code, Message: err.Error(), Cause: err},
			Duration:         s.now().Sub(start),
		}, redactedInput)
	}
	tenantID := ""
	if b, ok := scope.Current(ctx); ok {
		tenantID = b.Ref.TenantID
	}
	p, modelVer, payload, source, uReason := s.resolveProvider(evalCtx, tenantID, decl, opt)
	if uReason != nil {
		return s.finishAndLog(ctx, decl, opt, RawResult{
			DecisionID:       decisionID,
			ParentDecisionID: parentID,
			Undetermined:     uReason,
			Duration:         s.now().Sub(start),
		}, redactedInput)
	}
	var resp EvalResponse
	provName := "fallback"
	if p != nil {
		provName = p.Name()
		resp = p.Evaluate(evalCtx, EvalRequest{
			DecisionID:       decisionID,
			ParentDecisionID: parentID,
			DecisionName:     decl.Name,
			TenantID:         tenantID,
			ModelVersion:     modelVer,
			VersionPayload:   payload,
			InputJSON:        inputJSON,
			InputSchema:      decl.InputSchema,
			OutputSchema:     decl.OutputSchema,
			Attachments:      opt.Attachments,
			Deadline:         dl,
		})
	} else {
		resp = decl.Fallback(evalCtx, inputJSON)
	}
	if resp.ModelVersion != "" {
		modelVer = resp.ModelVersion
	}
	if errors.Is(evalCtx.Err(), context.DeadlineExceeded) && resp.Undetermined == nil {
		resp.Undetermined = &UndeterminedReason{Code: CodeTimeout, Message: "decision timed out", Cause: evalCtx.Err()}
	}
	return s.finalizeResponse(ctx, decl, opt, decisionID, parentID, provName, modelVer, source, redactedInput, resp, start)
}

func (s *Service) finalizeResponse(
	ctx context.Context,
	decl Declaration,
	opt EvalOptions,
	decisionID, parentID, provName, modelVer string,
	source ResolutionSource,
	redactedInput json.RawMessage,
	resp EvalResponse,
	start time.Time,
) RawResult {
	res := RawResult{
		DecisionID:       decisionID,
		ParentDecisionID: parentID,
		Provider:         provName,
		ModelVersion:     modelVer,
		ResolutionSource: source,
		Duration:         s.now().Sub(start),
	}
	if resp.Undetermined != nil {
		ur := *resp.Undetermined
		if !ur.Code.Valid() {
			ur.Code = CodeGeneral
		}
		res.Undetermined = &ur
		return s.finishAndLog(ctx, decl, opt, res, redactedInput)
	}
	if resp.Confidence != nil {
		if !validConfidence(*resp.Confidence) {
			res.Undetermined = &UndeterminedReason{Code: CodeParseError, Message: "confidence out of [0,1] range"}
			return s.finishAndLog(ctx, decl, opt, res, redactedInput)
		}
		c := *resp.Confidence
		res.Confidence = &c
	}
	if len(resp.ValueJSON) == 0 {
		res.Undetermined = &UndeterminedReason{Code: CodeParseError, Message: "empty provider output"}
		return s.finishAndLog(ctx, decl, opt, res, redactedInput)
	}
	if err := jsonschema.ValidateOutput(jsonschema.Compiled{MCP: decl.OutputSchema}, resp.ValueJSON); err != nil {
		code := CodeTypeMismatch
		if errors.Is(err, jsonschema.ErrMalformedJSON) {
			code = CodeParseError
		}
		res.Undetermined = &UndeterminedReason{Code: code, Message: err.Error(), Cause: err}
		return s.finishAndLog(ctx, decl, opt, res, redactedInput)
	}
	minConf := decl.MinConfidence
	if opt.MinConfidence != nil {
		minConf = opt.MinConfidence
	}
	if minConf != nil {
		if res.Confidence == nil || *res.Confidence < *minConf {
			res.Undetermined = &UndeterminedReason{Code: CodeLowConfidence, Message: fmt.Sprintf("confidence below threshold %.4f", *minConf)}
			return s.finishAndLog(ctx, decl, opt, res, redactedInput)
		}
	}
	res.Determined = true
	res.ValueJSON = append(json.RawMessage(nil), resp.ValueJSON...)
	return s.finishAndLog(ctx, decl, opt, res, redactedInput)
}

func (s *Service) finishAndLog(ctx context.Context, decl Declaration, opt EvalOptions, res RawResult, redactedInput json.RawMessage) RawResult {
	if s.cfg.LogStore == nil && s.cfg.AsyncLogs == nil {
		return res
	}
	pol := decl.LogPolicy
	if pol == "" {
		pol = s.cfg.DefaultLogPolicy
	}
	if !shouldLog(pol, res.Determined) {
		return res
	}
	b, hasScope := scope.Current(ctx)
	if !hasScope {
		return res
	}
	sens := append(append([]string(nil), decl.SensitiveFields...), opt.SensitiveFields...)
	redOut := redactDeclared(res.ValueJSON, decl.outputType, sens)
	rec := DecisionLogRecord{
		DecisionID:       res.DecisionID,
		ParentDecisionID: res.ParentDecisionID,
		TenantID:         b.Ref.TenantID,
		ScopeKind:        b.Ref.Kind,
		ScopeID:          b.Ref.ID,
		DecisionName:     decl.Name,
		Provider:         res.Provider,
		ModelVersion:     res.ModelVersion,
		ResolutionSource: res.ResolutionSource,
		Determined:       res.Determined,
		Confidence:       res.Confidence,
		InputRedacted:    redactedInput,
		OutputRedacted:   redOut,
		DurationMS:       res.Duration.Milliseconds(),
		CreatedAt:        s.now(),
	}
	if res.Undetermined != nil {
		rec.UndeterminedCode = res.Undetermined.Code
		rec.UndeterminedMsg = res.Undetermined.Message
	}
	reportErr := func(err error) {
		if err == nil {
			return
		}
		if s.cfg.OnLogError != nil {
			s.cfg.OnLogError(err)
		} else {
			slog.WarnContext(ctx, "decision log write failed", "decision_id", rec.DecisionID, "error", err)
		}
	}

	// Pitfall #1: Inside an active write UOW (especially SQLite single-writer),
	// defer logging to OnRootDisposed so it executes strictly AFTER the outer
	// transaction commits OR rolls back and releases its lock.
	if uow.InWriteTransaction(ctx) {
		detached := uow.Detach(context.WithoutCancel(ctx))
		store := s.cfg.LogStore
		asyncW := s.cfg.AsyncLogs
		uowMgr := s.cfg.UOWManager
		if err := uow.OnRootDisposed(ctx, func(_ context.Context, _ uow.Completion) error {
			if asyncW != nil {
				asyncW.Enqueue(detached, rec)
				return nil
			}
			err := writeLogDetached(detached, store, uowMgr, rec)
			reportErr(err)
			return nil
		}); err != nil {
			reportErr(err)
		}
		return res
	}
	if s.cfg.AsyncLogs != nil {
		s.cfg.AsyncLogs.Enqueue(ctx, rec)
		return res
	}
	reportErr(writeLogDetached(ctx, s.cfg.LogStore, s.cfg.UOWManager, rec))
	return res
}
