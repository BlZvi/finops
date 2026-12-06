package ai

import (
	"context"
	"encoding/json"
	"fmt"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	aoption "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/vertex"
	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/shared"
)

// OpenAIModel talks to any OpenAI-compatible chat completions endpoint.
type OpenAIModel struct {
	client openai.Client
	model  string
}

// NewOpenAI builds a client for baseURL (default https://api.openai.com/v1).
func NewOpenAI(baseURL, model, apiKey string) *OpenAIModel {
	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return &OpenAIModel{client: openai.NewClient(opts...), model: model}
}

func (m *OpenAIModel) Name() string { return "openai:" + m.model }

func (m *OpenAIModel) Chat(ctx context.Context, msgs []Message, tools []Tool) (Reply, error) {
	var ms []openai.ChatCompletionMessageParamUnion
	for _, x := range msgs {
		switch x.Role {
		case "system":
			ms = append(ms, openai.SystemMessage(x.Text))
		case "user":
			ms = append(ms, openai.UserMessage(x.Text))
		case "tool":
			ms = append(ms, openai.ToolMessage(x.Text, x.ToolCallID))
		case "assistant":
			am := openai.ChatCompletionAssistantMessageParam{}
			if x.Text != "" {
				am.Content.OfString = openai.String(x.Text)
			}
			for _, tc := range x.ToolCalls {
				am.ToolCalls = append(am.ToolCalls, openai.ChatCompletionMessageToolCallParam{ID: tc.ID,
					Function: openai.ChatCompletionMessageToolCallFunctionParam{Name: tc.Name, Arguments: string(tc.Args)}})
			}
			ms = append(ms, openai.ChatCompletionMessageParamUnion{OfAssistant: &am})
		}
	}
	p := openai.ChatCompletionNewParams{Model: m.model, Messages: ms}
	for _, t := range tools {
		p.Tools = append(p.Tools, openai.ChatCompletionToolParam{Function: shared.FunctionDefinitionParam{
			Name: t.Name, Description: openai.String(t.Description), Parameters: shared.FunctionParameters(t.Schema)}})
	}
	res, err := m.client.Chat.Completions.New(ctx, p)
	if err != nil {
		return Reply{}, err
	}
	if len(res.Choices) == 0 {
		return Reply{}, fmt.Errorf("model returned no choices")
	}
	msg := res.Choices[0].Message
	r := Reply{Text: msg.Content}
	for _, tc := range msg.ToolCalls {
		r.ToolCalls = append(r.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(tc.Function.Arguments)})
	}
	return r, nil
}

// AnthropicModel uses the Messages API.
type AnthropicModel struct {
	client anthropic.Client
	model  string
	label  string
}

// NewAnthropic builds a client.
func NewAnthropic(model, apiKey string) *AnthropicModel {
	return &AnthropicModel{client: anthropic.NewClient(aoption.WithAPIKey(apiKey)), model: model, label: "anthropic:" + model}
}

// NewAnthropicVertex builds a Claude-on-Vertex client authenticated with Application Default
// Credentials (the VM/pod service account on GCP; no API key). model is a Vertex model ID such as
// "claude-sonnet-4-5@20250929".
func NewAnthropicVertex(ctx context.Context, region, project, model string) (m *AnthropicModel, err error) {
	if region == "" || project == "" {
		return nil, fmt.Errorf("vertex requires ai.location and ai.project")
	}
	defer func() { // vertex.WithGoogleAuth panics when ADC is missing
		if r := recover(); r != nil {
			err = fmt.Errorf("vertex auth: %v", r)
		}
	}()
	c := anthropic.NewClient(vertex.WithGoogleAuth(ctx, region, project))
	return &AnthropicModel{client: c, model: model, label: "vertex-anthropic:" + model}, nil
}

func (m *AnthropicModel) Name() string { return m.label }

func (m *AnthropicModel) Chat(ctx context.Context, msgs []Message, tools []Tool) (Reply, error) {
	var system []anthropic.TextBlockParam
	var ms []anthropic.MessageParam
	var pendingResults []anthropic.ContentBlockParamUnion
	flush := func() {
		if len(pendingResults) > 0 {
			ms = append(ms, anthropic.NewUserMessage(pendingResults...))
			pendingResults = nil
		}
	}
	for _, x := range msgs {
		switch x.Role {
		case "system":
			system = append(system, anthropic.TextBlockParam{Text: x.Text})
		case "user":
			flush()
			ms = append(ms, anthropic.NewUserMessage(anthropic.NewTextBlock(x.Text)))
		case "tool":
			pendingResults = append(pendingResults, anthropic.NewToolResultBlock(x.ToolCallID, x.Text, false))
		case "assistant":
			flush()
			var blocks []anthropic.ContentBlockParamUnion
			if x.Text != "" {
				blocks = append(blocks, anthropic.NewTextBlock(x.Text))
			}
			for _, tc := range x.ToolCalls {
				var in any = map[string]any{}
				if len(tc.Args) > 0 {
					_ = json.Unmarshal(tc.Args, &in)
				}
				blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, in, tc.Name))
			}
			ms = append(ms, anthropic.NewAssistantMessage(blocks...))
		}
	}
	flush()
	p := anthropic.MessageNewParams{Model: anthropic.Model(m.model), MaxTokens: 4096, System: system, Messages: ms}
	for _, t := range tools {
		var req []string
		if r, ok := t.Schema["required"].([]string); ok {
			req = r
		}
		p.Tools = append(p.Tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name: t.Name, Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: t.Schema["properties"], Required: req}}})
	}
	res, err := m.client.Messages.New(ctx, p)
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	for _, b := range res.Content {
		switch b.Type {
		case "text":
			r.Text += b.Text
		case "tool_use":
			tu := b.AsToolUse()
			r.ToolCalls = append(r.ToolCalls, ToolCall{ID: tu.ID, Name: tu.Name, Args: tu.Input})
		}
	}
	return r, nil
}
