package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckSQLRejects(t *testing.T) {
	for _, q := range []string{"DELETE FROM x", "SELECT 1; DROP TABLE x", "  -- hi\n UPDATE x SET a=1", "", "/* c */ INSERT INTO x VALUES (1)"} {
		if _, err := CheckSQL(q); err == nil {
			t.Errorf("accepted %q", q)
		}
	}
	for _, q := range []string{"SELECT 1", "select 1;", "WITH a AS (SELECT 1) SELECT * FROM a", "-- c\nSELECT 2"} {
		if _, err := CheckSQL(q); err != nil {
			t.Errorf("rejected %q: %v", q, err)
		}
	}
}

type loopModel struct{ calls, toolless int }

func (m *loopModel) Name() string { return "fake" }
func (m *loopModel) Chat(ctx context.Context, msgs []Message, tools []Tool) (Reply, error) {
	m.calls++
	if len(tools) == 0 {
		m.toolless++
		return Reply{Text: "best effort"}, nil
	}
	return Reply{ToolCalls: []ToolCall{{ID: "x", Name: "list_accounts", Args: json.RawMessage(`{}`)}}}, nil
}

type countEx struct{ n int }

func (c *countEx) Tools() []Tool { return []Tool{{Name: "list_accounts"}} }
func (c *countEx) Call(ctx context.Context, n string, a json.RawMessage) (string, error) {
	c.n++
	return "[]", nil
}

func TestToolCallCap(t *testing.T) {
	m, ex := &loopModel{}, &countEx{}
	res, err := Ask(context.Background(), m, ex, "sys", "q")
	if err != nil {
		t.Fatal(err)
	}
	if ex.n != MaxToolCalls || m.toolless != 1 {
		t.Fatalf("tool calls=%d toolless=%d", ex.n, m.toolless)
	}
	if !strings.HasSuffix(res.Answer, "(stopped after 12 tool calls)") || !strings.Contains(res.Answer, "best effort") {
		t.Fatal(res.Answer)
	}
	if len(res.Log) != MaxToolCalls {
		t.Fatal(len(res.Log))
	}
}
