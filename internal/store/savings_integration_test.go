//go:build integration

package store

import (
	"context"
	"testing"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

func TestSavingsLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	const id = "it-sav"
	clean := func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM savings_findings WHERE account_id=$1`, id) }
	clean()
	defer clean()
	usd := func(v float64) *float64 { return &v }
	disk := core.Finding{Kind: core.CheckVolumes, Region: "us-east-1", ResourceID: "vol-1", MonthlySaving: usd(8), Confidence: core.Likely}
	ip := core.Finding{Kind: core.CheckIPs, Region: "eu-west-1", ResourceID: "ip-1", MonthlySaving: usd(3.65), Confidence: core.Likely}
	all := func(string, string) bool { return true }
	save := func(checked func(kind, region string) bool, fs ...core.Finding) map[string]Saving {
		t.Helper()
		if err := st.SaveFindings(ctx, "aws", id, fs, checked); err != nil {
			t.Fatal(err)
		}
		list, err := st.ListSavings(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Saving{}
		for _, s := range list {
			if s.AccountID == id {
				out[s.ResourceID] = s
			}
		}
		return out
	}

	got := save(all, disk, ip)
	if len(got) != 2 || got["vol-1"].Status != "open" || *got["vol-1"].MonthlySaving != 8 {
		t.Fatalf("%+v", got)
	}
	first := got["vol-1"].FirstSeen
	// The volume check failed, the IP check succeeded: only the IP is known to be gone.
	got = save(func(kind, _ string) bool { return kind != core.CheckVolumes })
	if got["vol-1"].Status != "open" || got["ip-1"].Status != "resolved" {
		t.Fatalf("%+v", got)
	}
	// Coming back reopens it and keeps its age.
	got = save(all, disk, ip)
	if got["ip-1"].Status != "open" || !got["vol-1"].FirstSeen.Equal(first) {
		t.Fatalf("%+v", got)
	}
	// A dismissed finding stays dismissed when seen again.
	if err := st.DismissSaving(ctx, got["vol-1"].ID, "kept for restore"); err != nil {
		t.Fatal(err)
	}
	if got = save(all, disk, ip); got["vol-1"].Status != "dismissed" || got["vol-1"].Reason != "kept for restore" {
		t.Fatalf("%+v", got)
	}
	open, err := st.ListSavings(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range open {
		if s.ResourceID == "vol-1" {
			t.Fatal("dismissed finding listed as open")
		}
	}
	if err := st.ReopenSaving(ctx, got["vol-1"].ID); err != nil {
		t.Fatal(err)
	}
	if got = save(all, disk, ip); got["vol-1"].Status != "open" {
		t.Fatalf("%+v", got)
	}
	if err := st.DismissSaving(ctx, -1, ""); err != ErrNotFound {
		t.Fatal(err)
	}
}
