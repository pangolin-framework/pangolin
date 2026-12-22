package openai

import (
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
	"github.com/pangolin-framework/pangolin/modules/ai"
)

func buildNewParams(model string, req ai.GenerateRequest) (responses.ResponseNewParams, error) {
	items, err := buildInputItems(req.Messages, req.OpaqueContext)
	if err != nil {
		return responses.ResponseNewParams{}, err
	}
	params := responses.ResponseNewParams{
		Model: model,
	}
	if len(items) > 0 {
		params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: items}
	}
	if strings.TrimSpace(req.Instructions) != "" {
		params.Instructions = sdk.String(req.Instructions)
	}
	if req.MaxOutputTokens > 0 {
		params.MaxOutputTokens = sdk.Int(req.MaxOutputTokens)
	}
	if req.Temperature != nil {
		params.Temperature = sdk.Float(*req.Temperature)
	}
	if strings.TrimSpace(req.PreviousResponseID) != "" {
		params.PreviousResponseID = sdk.String(req.PreviousResponseID)
	}
	if req.AutoCompactTokens > 0 {
		params.ContextManagement = []responses.ResponseNewParamsContextManagement{{
			Type:             "compaction",
			CompactThreshold: sdk.Int(req.AutoCompactTokens),
		}}
	}
	if len(req.Tools) > 0 {
		tools := make([]responses.ToolUnionParam, 0, len(req.Tools))
		for _, t := range req.Tools {
			fn := responses.FunctionToolParam{
				Name:       t.Name,
				Parameters: t.Parameters,
				Strict:     sdk.Bool(t.Strict),
			}
			if strings.TrimSpace(t.Description) != "" {
				fn.Description = sdk.String(t.Description)
			}
			tools = append(tools, responses.ToolUnionParam{OfFunction: &fn})
		}
		params.Tools = tools
	}
	if req.OutputFormat != nil {
		cfg := &responses.ResponseFormatTextJSONSchemaConfigParam{
			Name:   req.OutputFormat.Name,
			Schema: req.OutputFormat.Schema,
			Strict: sdk.Bool(req.OutputFormat.Strict),
		}
		if strings.TrimSpace(req.OutputFormat.Description) != "" {
			cfg.Description = sdk.String(req.OutputFormat.Description)
		}
		params.Text = responses.ResponseTextConfigParam{
			Format: responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: cfg},
		}
	}
	return params, nil
}

func buildInputItems(messages []ai.Message, opaque json.RawMessage) ([]responses.ResponseInputItemUnionParam, error) {
	items := make([]responses.ResponseInputItemUnionParam, 0, len(messages))
	if len(opaque) > 0 {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(opaque, &rawItems); err != nil {
			return nil, fmt.Errorf("%w: invalid opaque context: %w", ai.ErrInvalid, err)
		}
		for _, raw := range rawItems {
			if !json.Valid(raw) {
				return nil, fmt.Errorf("%w: invalid opaque context item JSON", ai.ErrInvalid)
			}
			var decoded any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				return nil, fmt.Errorf("%w: invalid opaque context item: %w", ai.ErrInvalid, err)
			}
			items = append(items, param.Override[responses.ResponseInputItemUnionParam](decoded))
		}
	}
	for _, m := range messages {
		var textParts []string
		for _, part := range m.Parts {
			switch part.Type {
			case "text":
				textParts = append(textParts, part.Text)
			case "tool_call":
				if part.ToolCall != nil {
					items = append(items, responses.ResponseInputItemParamOfFunctionCall(
						string(part.ToolCall.Arguments),
						part.ToolCall.ID,
						part.ToolCall.Name,
					))
				}
			case "tool_result":
				if part.ToolResult != nil {
					out := responses.ResponseInputItemParamOfFunctionCallOutput(part.ToolResult.Content)
					if out.OfFunctionCallOutput != nil {
						out.OfFunctionCallOutput.CallID = sdk.String(part.ToolResult.CallID)
						if part.ToolResult.Name != "" {
							out.OfFunctionCallOutput.Name = sdk.String(part.ToolResult.Name)
						}
					}
					items = append(items, out)
				}
			}
		}
		if len(textParts) > 0 {
			joined := strings.Join(textParts, "\n")
			role := responses.EasyInputMessageRoleUser
			switch m.Role {
			case ai.RoleSystem:
				role = responses.EasyInputMessageRoleSystem
			case ai.RoleDeveloper:
				role = responses.EasyInputMessageRoleDeveloper
			case ai.RoleAssistant:
				role = responses.EasyInputMessageRoleAssistant
			case ai.RoleUser:
				role = responses.EasyInputMessageRoleUser
			}
			items = append(items, responses.ResponseInputItemParamOfMessage(joined, role))
		}
	}
	return items, nil
}

func mapResponse(resp *responses.Response) ai.GenerateResponse {
	if resp == nil {
		return ai.GenerateResponse{FinishReason: ai.FinishIncomplete}
	}
	var text strings.Builder
	var parts []ai.ContentPart
	var calls []ai.ToolCall
	refused := false

	for _, item := range resp.Output {
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				switch c.Type {
				case "output_text":
					text.WriteString(c.Text)
					parts = append(parts, ai.ContentPart{Type: "text", Text: c.Text})
				case "refusal":
					refused = true
				}
			}
		case "function_call":
			fc := item.AsFunctionCall()
			tc := ai.ToolCall{
				ID:        fc.CallID,
				Name:      fc.Name,
				Arguments: json.RawMessage(fc.Arguments),
			}
			calls = append(calls, tc)
			parts = append(parts, ai.ContentPart{Type: "tool_call", ToolCall: &tc})
		}
	}

	finish := ai.FinishStop
	switch {
	case refused:
		finish = ai.FinishRefusal
	case resp.Status == responses.ResponseStatusCancelled:
		finish = ai.FinishCancelled
	case resp.Status == responses.ResponseStatusIncomplete:
		if resp.IncompleteDetails.Reason == "max_output_tokens" {
			finish = ai.FinishLength
		} else {
			finish = ai.FinishIncomplete
		}
	case resp.Status != responses.ResponseStatusCompleted:
		finish = ai.FinishIncomplete
	case len(calls) > 0:
		finish = ai.FinishToolCalls
	}

	var opaque json.RawMessage
	if len(resp.Output) > 0 {
		if raw, err := json.Marshal(resp.Output); err == nil {
			opaque = raw
		}
	}
	return ai.GenerateResponse{
		ResponseID: resp.ID,
		Model:      string(resp.Model),
		Message: ai.Message{
			ID:    resp.ID,
			Role:  ai.RoleAssistant,
			Parts: parts,
		},
		Text:         text.String(),
		ToolCalls:    calls,
		FinishReason: finish,
		Usage: ai.Usage{
			InputTokens:  resp.Usage.InputTokens,
			OutputTokens: resp.Usage.OutputTokens,
			TotalTokens:  resp.Usage.TotalTokens,
		},
		OpaqueContext: opaque,
	}
}
