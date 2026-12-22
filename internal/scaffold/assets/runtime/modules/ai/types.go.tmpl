// Package ai defines provider-neutral model IR, small capability interfaces,
// and startup-compiled structured decision execution without importing any
// provider SDK, aitools, aiagent, aiworkspace, mcp, or transport/http.
package ai

import (
	"encoding/json"
	"errors"
)

var (
	ErrCapabilityMissing = errors.New("AI_CAPABILITY_MISSING")
	ErrInvalid           = errors.New("AI_INVALID")
	ErrRefusal           = errors.New("AI_REFUSAL")
	ErrTruncated         = errors.New("AI_TRUNCATED")
	ErrIncomplete        = errors.New("AI_INCOMPLETE")
	ErrSchemaMismatch    = errors.New("AI_SCHEMA_MISMATCH")
	ErrValidation        = errors.New("AI_VALIDATION_FAILED")
)

// Role identifies the speaker role of a neutral conversation message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleDeveloper Role = "developer"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// FinishReason captures why a model generation stopped.
type FinishReason string

const (
	FinishStop       FinishReason = "stop"
	FinishLength     FinishReason = "length"
	FinishRefusal    FinishReason = "refusal"
	FinishToolCalls  FinishReason = "tool_calls"
	FinishCancelled  FinishReason = "cancelled"
	FinishIncomplete FinishReason = "incomplete"
)

// ContentPart represents a typed piece of content inside a Message.
type ContentPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ToolCall   *ToolCall       `json:"tool_call,omitempty"`
	ToolResult *ToolResult     `json:"tool_result,omitempty"`
	Raw        json.RawMessage `json:"raw,omitempty"`
}

// ToolCall represents a model-requested tool invocation.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult represents the output returned to the model for one ToolCall.
type ToolResult struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// Message is the provider-neutral history unit stored in ConversationStore.
type Message struct {
	ID    string        `json:"id,omitempty"`
	Role  Role          `json:"role"`
	Parts []ContentPart `json:"parts"`
}

// TextMessage creates a simple single-part text Message.
func TextMessage(role Role, text string) Message {
	return Message{
		Role:  role,
		Parts: []ContentPart{{Type: "text", Text: text}},
	}
}

// ToolSpec describes one function tool exposed to a model request.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
	Strict      bool           `json:"strict,omitempty"`
}

// Usage records token accounting reported by a model provider.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// OutputFormat configures structured JSON output for a generation request.
type OutputFormat struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Schema      map[string]any `json:"schema"`
	Strict      bool           `json:"strict"`
}

// GenerateRequest carries one provider-neutral generation request.
type GenerateRequest struct {
	Model              string
	Instructions       string
	Messages           []Message
	Tools              []ToolSpec
	OutputFormat       *OutputFormat
	MaxOutputTokens    int64
	Temperature        *float64
	PreviousResponseID string
	AutoCompactTokens  int64
	OpaqueContext      json.RawMessage
}

// GenerateResponse carries one provider-neutral generation result.
type GenerateResponse struct {
	ResponseID    string
	Model         string
	Message       Message
	Text          string
	ToolCalls     []ToolCall
	FinishReason  FinishReason
	Usage         Usage
	OpaqueContext json.RawMessage
}

// StreamEventKind classifies incremental streaming events.
type StreamEventKind string

const (
	StreamEventStart       StreamEventKind = "start"
	StreamEventTextDelta   StreamEventKind = "text_delta"
	StreamEventToolCall    StreamEventKind = "tool_call"
	StreamEventCompleted   StreamEventKind = "completed"
	StreamEventError       StreamEventKind = "error"
)

// StreamEvent represents one incremental update from a Streamer.
type StreamEvent struct {
	Kind      StreamEventKind
	TextDelta string
	ToolCall  *ToolCall
	Response  *GenerateResponse
	Err       error
}

// CompactRequest requests provider-side context compaction.
type CompactRequest struct {
	Model              string
	Instructions       string
	Messages           []Message
	PreviousResponseID string
	OpaqueContext      json.RawMessage
}

// CompactResponse stores the compacted provider-opaque context payload.
type CompactResponse struct {
	ResponseID    string
	Model         string
	OpaqueContext json.RawMessage
	Usage         Usage
}
