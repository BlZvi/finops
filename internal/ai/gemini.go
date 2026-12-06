package ai

import (
	"context"
	"encoding/json"
	"fmt"

	"google.golang.org/genai"
)

// GeminiModel talks to Gemini on Vertex AI using Application Default Credentials.
type GeminiModel struct {
	client *genai.Client
	model  string
}

// NewGeminiVertex builds a Vertex AI client. model is e.g. "gemini-2.5-pro".
func NewGeminiVertex(ctx context.Context, location, project, model string) (*GeminiModel, error) {
	if location == "" || project == "" {
		return nil, fmt.Errorf("vertex requires ai.location and ai.project")
	}
	c, err := genai.NewClient(ctx, &genai.ClientConfig{Backend: genai.BackendVertexAI, Project: project, Location: location})
	if err != nil {
		return nil, fmt.Errorf("vertex auth: %w", err)
	}
	return &GeminiModel{client: c, model: model}, nil
}

func (m *GeminiModel) Name() string { return "vertex-gemini:" + m.model }

func (m *GeminiModel) Chat(ctx context.Context, msgs []Message, tools []Tool) (Reply, error) {
	cfg := &genai.GenerateContentConfig{}
	var contents []*genai.Content
	var results []*genai.Part // consecutive tool results are sent as one user turn
	flush := func() {
		if len(results) > 0 {
			contents = append(contents, &genai.Content{Role: genai.RoleUser, Parts: results})
			results = nil
		}
	}
	for _, x := range msgs {
		switch x.Role {
		case "system":
			cfg.SystemInstruction = &genai.Content{Parts: []*genai.Part{genai.NewPartFromText(x.Text)}}
		case "user":
			flush()
			contents = append(contents, &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{genai.NewPartFromText(x.Text)}})
		case "tool":
			results = append(results, genai.NewPartFromFunctionResponse(x.ToolName, map[string]any{"output": x.Text}))
		case "assistant":
			flush()
			var parts []*genai.Part
			if x.Text != "" {
				parts = append(parts, genai.NewPartFromText(x.Text))
			}
			for _, tc := range x.ToolCalls {
				args := map[string]any{}
				if len(tc.Args) > 0 {
					_ = json.Unmarshal(tc.Args, &args)
				}
				p := genai.NewPartFromFunctionCall(tc.Name, args)
				p.ThoughtSignature = tc.Signature
				parts = append(parts, p)
			}
			contents = append(contents, &genai.Content{Role: genai.RoleModel, Parts: parts})
		}
	}
	flush()
	if len(tools) > 0 {
		var decls []*genai.FunctionDeclaration
		for _, t := range tools {
			decls = append(decls, &genai.FunctionDeclaration{Name: t.Name, Description: t.Description, ParametersJsonSchema: t.Schema})
		}
		cfg.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
	}
	res, err := m.client.Models.GenerateContent(ctx, m.model, contents, cfg)
	if err != nil {
		return Reply{}, err
	}
	if len(res.Candidates) == 0 || res.Candidates[0].Content == nil {
		return Reply{}, fmt.Errorf("gemini returned no content")
	}
	var r Reply
	n := 0
	for _, p := range res.Candidates[0].Content.Parts {
		switch {
		case p.FunctionCall != nil:
			args, _ := json.Marshal(p.FunctionCall.Args)
			id := p.FunctionCall.ID
			if id == "" {
				id = fmt.Sprintf("%s-%d", p.FunctionCall.Name, n)
			}
			n++
			r.ToolCalls = append(r.ToolCalls, ToolCall{ID: id, Name: p.FunctionCall.Name, Args: args, Signature: p.ThoughtSignature})
		case p.Text != "" && !p.Thought:
			r.Text += p.Text
		}
	}
	return r, nil
}
