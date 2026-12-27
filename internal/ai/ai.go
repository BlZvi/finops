// Package ai answers cost questions with an LLM that can call read-only tools.
package ai

import (
	"context"
	"encoding/json"
	"strings"
)

// MaxToolCalls bounds the tool-use loop.
const MaxToolCalls = 12

// Message is a provider-neutral chat message.
type Message struct {
	Role       string // system | user | assistant | tool
	Text       string
	ToolCalls  []ToolCall // assistant
	ToolCallID string     // tool result
	ToolName   string     // tool result: name of the tool that produced it
}

// ToolCall is a model-requested tool invocation.
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
	// Signature is opaque provider state that must be echoed back with the call (Gemini thought signatures).
	Signature []byte
}

// Tool describes a callable tool (JSON-schema parameters).
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any // {"type":"object","properties":...,"required":[...]}
}

// Reply is one model turn.
type Reply struct {
	Text      string
	ToolCalls []ToolCall
}

// Model is a chat model with tool support.
type Model interface {
	Name() string
	Chat(ctx context.Context, msgs []Message, tools []Tool) (Reply, error)
}

// Executor runs tools.
type Executor interface {
	Tools() []Tool
	Call(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// SQLLogEntry records one tool call for ai_runs.sql_log.
type SQLLogEntry struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Error  string          `json:"error,omitempty"`
	Result string          `json:"result_preview,omitempty"`
}

// Result is the outcome of Ask.
type Result struct {
	Answer string
	Log    []SQLLogEntry
}

const stoppedLine = "(stopped after 12 tool calls)"

// Ask runs the tool loop for question.
func Ask(ctx context.Context, m Model, ex Executor, system, question string) (*Result, error) {
	msgs := []Message{{Role: "system", Text: system}, {Role: "user", Text: question}}
	res := &Result{}
	calls := 0
	for {
		tools := ex.Tools()
		capped := calls >= MaxToolCalls
		if capped {
			msgs = append(msgs, Message{Role: "user", Text: "Tool call limit reached. Answer now with what you know and state your assumptions."})
			tools = nil
		}
		reply, err := m.Chat(ctx, msgs, tools)
		if err != nil {
			return nil, err
		}
		if capped {
			res.Answer = strings.TrimSpace(reply.Text) + "\n\n" + stoppedLine
			return res, nil
		}
		if len(reply.ToolCalls) == 0 {
			res.Answer = strings.TrimSpace(reply.Text)
			return res, nil
		}
		msgs = append(msgs, Message{Role: "assistant", Text: reply.Text, ToolCalls: reply.ToolCalls})
		for _, tc := range reply.ToolCalls {
			entry := SQLLogEntry{Tool: tc.Name, Args: tc.Args}
			var out string
			if calls >= MaxToolCalls {
				out = "error: tool call limit reached"
			} else {
				calls++
				o, err := ex.Call(ctx, tc.Name, tc.Args)
				if err != nil {
					out = "error: " + err.Error()
					entry.Error = err.Error()
				} else {
					out = o
					entry.Result = preview(o)
				}
			}
			res.Log = append(res.Log, entry)
			msgs = append(msgs, Message{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Name, Text: out})
		}
	}
}

func preview(s string) string {
	if len(s) > 500 {
		return s[:500] + "…"
	}
	return s
}

// SystemPrompt describes the readable schema and answering rules.
const SystemPrompt = `You are a FinOps analyst for a multi-cloud (AWS, Azure, GCP) cost database in PostgreSQL.
Answer using the tools; never invent numbers. Readable tables:
- cost_daily(day date, cloud text, account_id text, service text, region text, usage_type text, tags jsonb, cost numeric, currency text)
  Rows with usage_type LIKE 'tag:%' are per-tag breakdowns (tags->>key); they duplicate the untagged rows, so always filter usage_type NOT LIKE 'tag:%' for totals.
- accounts(cloud, account_id, name, parent_id, tags, last_synced_at)
- budgets_snapshot(cloud, account_id, name, limit_amount, actual, forecast, currency, captured_at) - append-only; use the latest captured_at per budget.
- showback(dimension text, from_day date, to_day date): function returning (day, cloud, account_id, currency, value, cost) per value of a tag key; value '' is the untagged rest. to_day is exclusive.
- budget_burn(cloud, account_id, name, status, out_on, actual, limit_amount, per_day, currency) - when each budget runs out.
- anomalies(id, cloud, account_id, service, start_day, end_day, impact, detected_at, source)
- savings_findings(cloud, account_id, kind, region, resource_id, name, owner, detail, monthly_saving, confidence, status, first_seen, last_seen, resolved_at)
  status is open, resolved or dismissed. monthly_saving is a USD list-price estimate; only confidence='likely' rows may be totalled as savings, 'review' rows may still be needed.
- sync_runs(connection_id, started_at, finished_at, status, error, rows)
- rule_applications(rule_id, cloud, account_id, external_id, status, applied_at, error), rules_public(id, name, kind, enabled)
Costs of different currencies must not be summed without saying so.
In the final answer: cite the numbers you used (with periods and scope) and state your assumptions. Be concise; use markdown.`
