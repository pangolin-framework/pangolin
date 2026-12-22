// Package openai implements provider-neutral modules/ai capability interfaces
// backed by the official OpenAI Go SDK (Responses API). No SDK type leaks past
// this package boundary.
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

// Config configures the OpenAI Responses API adapter.
type Config struct {
	APIKey               keyring.SecretBytes
	BaseURL              string
	AllowInsecureBaseURL bool
	Organization         string
	Project              string
	DefaultModel         string
	Timeout              time.Duration
	MaxRetries           int
	HTTPClient           *http.Client
	Clock                clock.Clock
}

// Client implements ai.Generator, ai.Streamer, ai.StructuredGenerator, and
// ai.Compactor while encapsulating all OpenAI SDK types internally.
type Client struct {
	client       sdk.Client
	defaultModel string
	timeout      time.Duration
	clock        clock.Clock
}

var (
	_ ai.Generator           = (*Client)(nil)
	_ ai.Streamer            = (*Client)(nil)
	_ ai.StructuredGenerator = (*Client)(nil)
	_ ai.Compactor           = (*Client)(nil)
)

// New constructs a validated OpenAI Responses API adapter.
func New(cfg Config) (*Client, error) {
	if cfg.APIKey.IsEmpty() {
		return nil, fmt.Errorf("%w: API key is required", ai.ErrInvalid)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("%w: negative max retries", ai.ErrInvalid)
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("%w: invalid base URL", ai.ErrInvalid)
		}
		if u.Scheme != "https" && !(cfg.AllowInsecureBaseURL && u.Scheme == "http") {
			return nil, fmt.Errorf("%w: base URL must use https", ai.ErrInvalid)
		}
	}
	opts := []option.RequestOption{
		option.WithAPIKey(string(cfg.APIKey.Bytes())),
		option.WithMaxRetries(cfg.MaxRetries),
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		trimmed := strings.TrimSpace(cfg.BaseURL)
		opts = append(opts, option.WithBaseURL(trimmed))
		if cfg.AllowInsecureBaseURL && strings.HasPrefix(strings.ToLower(trimmed), "http://") {
			opts = append(opts, option.WithUnsafeAllowHTTP())
		}
	}
	if strings.TrimSpace(cfg.Organization) != "" {
		opts = append(opts, option.WithOrganization(strings.TrimSpace(cfg.Organization)))
	}
	if strings.TrimSpace(cfg.Project) != "" {
		opts = append(opts, option.WithProject(strings.TrimSpace(cfg.Project)))
	}
	if cfg.HTTPClient != nil {
		opts = append(opts, option.WithHTTPClient(cfg.HTTPClient))
	} else {
		opts = append(opts, option.WithHTTPClient(&http.Client{Timeout: cfg.Timeout}))
	}
	return &Client{
		client:       sdk.NewClient(opts...),
		defaultModel: strings.TrimSpace(cfg.DefaultModel),
		timeout:      cfg.Timeout,
		clock:        clock.Effective(cfg.Clock),
	}, nil
}

func (c *Client) effectiveModel(model string) (string, error) {
	m := strings.TrimSpace(model)
	if m == "" {
		m = c.defaultModel
	}
	if m == "" {
		return "", fmt.Errorf("%w: model is required", ai.ErrInvalid)
	}
	return m, nil
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.timeout)
}

// Generate performs a single non-streaming Responses API call.
func (c *Client) Generate(ctx context.Context, req ai.GenerateRequest) (ai.GenerateResponse, error) {
	if ctx == nil {
		return ai.GenerateResponse{}, ai.ErrInvalid
	}
	model, err := c.effectiveModel(req.Model)
	if err != nil {
		return ai.GenerateResponse{}, err
	}
	params, err := buildNewParams(model, req)
	if err != nil {
		return ai.GenerateResponse{}, err
	}
	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()
	resp, err := c.client.Responses.New(callCtx, params)
	if err != nil {
		return ai.GenerateResponse{}, err
	}
	return mapResponse(resp), nil
}

// GenerateStructured enforces strict JSON Schema output via Responses API.
func (c *Client) GenerateStructured(ctx context.Context, req ai.GenerateRequest) (ai.GenerateResponse, error) {
	if req.OutputFormat == nil || !req.OutputFormat.Strict || len(req.OutputFormat.Schema) == 0 {
		return ai.GenerateResponse{}, fmt.Errorf("%w: strict output format schema is required", ai.ErrInvalid)
	}
	return c.Generate(ctx, req)
}

// Stream executes a streaming Responses API call and delivers neutral events.
func (c *Client) Stream(ctx context.Context, req ai.GenerateRequest, emit func(ai.StreamEvent) error) (ai.GenerateResponse, error) {
	if ctx == nil {
		return ai.GenerateResponse{}, ai.ErrInvalid
	}
	model, err := c.effectiveModel(req.Model)
	if err != nil {
		return ai.GenerateResponse{}, err
	}
	params, err := buildNewParams(model, req)
	if err != nil {
		return ai.GenerateResponse{}, err
	}
	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	stream := c.client.Responses.NewStreaming(callCtx, params)
	defer stream.Close()

	var textBuf strings.Builder
	var completed *responses.Response
	var toolCalls []ai.ToolCall
	started := false

	send := func(ev ai.StreamEvent) error {
		if emit == nil {
			return nil
		}
		return emit(ev)
	}

	for stream.Next() {
		ev := stream.Current()
		if !started && ev.Type == "response.created" {
			started = true
			if err := send(ai.StreamEvent{Kind: ai.StreamEventStart}); err != nil {
				return ai.GenerateResponse{}, err
			}
		}
		switch ev.Type {
		case "response.output_text.delta":
			textBuf.WriteString(ev.Delta)
			if err := send(ai.StreamEvent{Kind: ai.StreamEventTextDelta, TextDelta: ev.Delta}); err != nil {
				return ai.GenerateResponse{}, err
			}
		case "response.output_item.done":
			if ev.Item.Type == "function_call" {
				fc := ev.Item.AsFunctionCall()
				tc := ai.ToolCall{
					ID:        fc.CallID,
					Name:      fc.Name,
					Arguments: json.RawMessage(fc.Arguments),
				}
				toolCalls = append(toolCalls, tc)
				if err := send(ai.StreamEvent{Kind: ai.StreamEventToolCall, ToolCall: &tc}); err != nil {
					return ai.GenerateResponse{}, err
				}
			}
		case "response.completed", "response.incomplete":
			rCopy := ev.Response
			completed = &rCopy
		case "response.failed", "error":
			msg := strings.TrimSpace(ev.Message)
			if msg == "" {
				msg = "openai stream error"
			}
			sErr := errors.New(msg)
			_ = send(ai.StreamEvent{Kind: ai.StreamEventError, Err: sErr})
			return ai.GenerateResponse{}, sErr
		}
	}
	if err := stream.Err(); err != nil {
		return ai.GenerateResponse{}, err
	}
	var out ai.GenerateResponse
	if completed != nil {
		out = mapResponse(completed)
		if out.Text == "" && textBuf.Len() > 0 {
			out.Text = textBuf.String()
		}
		if len(out.ToolCalls) == 0 && len(toolCalls) > 0 {
			out.ToolCalls = toolCalls
		}
	} else {
		out = ai.GenerateResponse{
			Model:        model,
			Text:         textBuf.String(),
			ToolCalls:    toolCalls,
			FinishReason: ai.FinishIncomplete,
			Message:      ai.TextMessage(ai.RoleAssistant, textBuf.String()),
		}
	}
	if err := send(ai.StreamEvent{Kind: ai.StreamEventCompleted, Response: &out}); err != nil {
		return ai.GenerateResponse{}, err
	}
	return out, nil
}

// Compact calls OpenAI Responses API explicit compaction and returns an opaque
// provider context snapshot suitable for ProviderContextStore.
func (c *Client) Compact(ctx context.Context, req ai.CompactRequest) (ai.CompactResponse, error) {
	if ctx == nil {
		return ai.CompactResponse{}, ai.ErrInvalid
	}
	model, err := c.effectiveModel(req.Model)
	if err != nil {
		return ai.CompactResponse{}, err
	}
	items, err := buildInputItems(req.Messages, req.OpaqueContext)
	if err != nil {
		return ai.CompactResponse{}, err
	}
	params := responses.ResponseCompactParams{
		Model: responses.ResponseCompactParamsModel(model),
	}
	if strings.TrimSpace(req.Instructions) != "" {
		params.Instructions = sdk.String(req.Instructions)
	}
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		params.PreviousResponseID = sdk.String(req.PreviousResponseID)
	}
	if len(items) > 0 {
		params.Input = responses.ResponseCompactParamsInputUnion{
			OfResponseInputItemArray: items,
		}
	}
	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()
	compacted, err := c.client.Responses.Compact(callCtx, params)
	if err != nil {
		return ai.CompactResponse{}, err
	}
	opaque, err := json.Marshal(compacted.Output)
	if err != nil {
		return ai.CompactResponse{}, err
	}
	return ai.CompactResponse{
		ResponseID:    compacted.ID,
		Model:         model,
		OpaqueContext: opaque,
		Usage: ai.Usage{
			InputTokens:  compacted.Usage.InputTokens,
			OutputTokens: compacted.Usage.OutputTokens,
			TotalTokens:  compacted.Usage.TotalTokens,
		},
	}, nil
}
