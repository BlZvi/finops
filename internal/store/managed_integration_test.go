//go:build integration

package store

import (
	"context"
	"testing"
)

func TestManagedAllocations(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx)
	if err != nil {
		t.Skip(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const worker = "it-config-worker"
	read := func(id string) Connection {
		return Connection{ID: id, Name: id, Cloud: "gcp", Method: "adc", Worker: worker, Mode: "read", Enabled: true, Spec: []byte(`{"params":{"billing_mode":"allocation"}}`)}
	}
	a, b, unmanaged := read("it-config-a"), read("it-config-b"), read("it-config-c")
	for _, c := range []Connection{a, b, unmanaged} {
		_ = st.DeleteConnection(ctx, c.Name)
		defer st.DeleteConnection(ctx, c.Name)
	}
	if err := st.UpsertConnection(ctx, unmanaged); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.ApplyAllocations(ctx, worker, []Connection{a, b}); err != nil {
			t.Fatal(err)
		}
		a.ID = "it-config-new-id"
	}
	if err := st.ApplyAllocations(ctx, worker, []Connection{a, unmanaged}); err == nil {
		t.Fatal("overwrote unrelated config")
	}
	reassigned := a
	reassigned.Spec = []byte(`{"params":{"billing_mode":"allocation","project_id":"different-project"}}`)
	if err := st.ApplyAllocations(ctx, worker, []Connection{reassigned}); err == nil {
		t.Fatal("existing connection name was transferred to a different project")
	}
	if prev, err := st.GetConnection(ctx, b.Name); err != nil || !prev.Enabled {
		t.Fatal("partial update", err)
	}
	if err := st.ApplyAllocations(ctx, worker, []Connection{a}); err != nil {
		t.Fatal(err)
	}
	if prev, err := st.GetConnection(ctx, b.Name); err != nil || prev.Enabled {
		t.Fatal("old reader still enabled", err)
	}
	if prev, err := st.GetConnection(ctx, a.Name); err != nil || !prev.Enabled || prev.ID != a.Name {
		t.Fatal("reader history lost", err)
	}
	if prev, err := st.GetConnection(ctx, unmanaged.Name); err != nil || !prev.Enabled {
		t.Fatal("unmanaged modified", err)
	}
}
