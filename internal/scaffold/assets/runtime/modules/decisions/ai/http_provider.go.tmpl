package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/platform/httpclient"
)

// HTTPProviderConfig configures an outbound typed decision HTTP adapter built
// on platform/httpclient (SSRF protection, circuit breaker, retry, traceparent).
type HTTPProviderConfig struct {
	Name         string
	EndpointURL  string
	ModelVersion string
	Headers      map[string]string
	ClientConfig httpclient.Config
	MaxRespBytes int64
}

// HTTPProvider invokes an external typed decision HTTP endpoint with strict
// SSRF protection and pinned model versions.
type HTTPProvider struct {
	name         string
	endpointURL  string
	modelVersion string
	headers      map[string]string
	client       *http.Client
	maxRespBytes int64
}

var _ decisions.Provider = (*HTTPProvider)(nil)

func NewHTTPProvider(cfg HTTPProviderConfig) (*HTTPProvider, error) {
	if err := ValidatePinnedModel(cfg.ModelVersion); err != nil {
		return nil, err
	}
	if err := httpclient.ValidateTargetURL(cfg.EndpointURL, cfg.ClientConfig.AllowHTTP, cfg.ClientConfig.AllowPrivate); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "ai-http"
	}
	client, err := httpclient.New(cfg.ClientConfig)
	if err != nil {
		return nil, err
	}
	maxResp := cfg.MaxRespBytes
	if maxResp <= 0 {
		maxResp = 1 << 20
	}
	hdrs := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		hdrs[k] = v
	}
	return &HTTPProvider{
		name:         name,
		endpointURL:  cfg.EndpointURL,
		modelVersion: strings.TrimSpace(cfg.ModelVersion),
		headers:      hdrs,
		client:       client,
		maxRespBytes: maxResp,
	}, nil
}

func (p *HTTPProvider) Name() string { return p.name }

func (p *HTTPProvider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsConfidence: true, SupportsDynamic: true}
}

func (p *HTTPProvider) ValidateDeclaration(decisions.Declaration) error { return nil }

func (p *HTTPProvider) Evaluate(ctx context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	reqModel := p.modelVersion
	if req.ModelVersion != "" {
		if err := ValidatePinnedModel(req.ModelVersion); err != nil {
			return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error(), Cause: err}}
		}
		reqModel = strings.TrimSpace(req.ModelVersion)
	}
	body, err := json.Marshal(map[string]any{
		"decision_id":   req.DecisionID,
		"decision_name": req.DecisionName,
		"tenant_id":     req.TenantID,
		"model_version": reqModel,
		"input":         json.RawMessage(req.InputJSON),
	})
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeInvalidInput, Message: err.Error(), Cause: err}}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpointURL, bytes.NewReader(body))
	if err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: err.Error(), Cause: err}}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	for k, v := range p.headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		code := decisions.CodeProviderUnavailable
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = decisions.CodeTimeout
		}
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: code, Message: err.Error(), Cause: err}}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, p.maxRespBytes+1))
	if err != nil {
		code := decisions.CodeProviderUnavailable
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = decisions.CodeTimeout
		}
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: code, Message: err.Error(), Cause: err}}
	}
	if int64(len(raw)) > p.maxRespBytes {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: "oversized HTTP response"}}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: "upstream HTTP status " + resp.Status}}
	}
	var out struct {
		Value      json.RawMessage `json:"value"`
		Confidence *float64        `json:"confidence"`
		Model      string          `json:"model_version"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
	}
	ver := reqModel
	if out.Model != "" {
		if err := ValidatePinnedModel(out.Model); err != nil {
			return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeParseError, Message: err.Error(), Cause: err}}
		}
		ver = strings.TrimSpace(out.Model)
	}
	return decisions.EvalResponse{ValueJSON: out.Value, Confidence: out.Confidence, ModelVersion: ver}
}
