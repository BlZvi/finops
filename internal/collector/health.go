package collector

import (
	"context"
	"fmt"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

const staleKeyPrefix = "stale:"

// DefaultStaleAfter derives how old a connection's last successful sync may be from the sync cron:
// two full intervals plus 15 minutes of slack, so one missed or failed run does not alert.
func DefaultStaleAfter(schedule string) (time.Duration, error) {
	sched, err := cron.ParseStandard(schedule)
	if err != nil {
		return 0, fmt.Errorf("sync_schedule %q: %w", schedule, err)
	}
	t0 := time.Now()
	t1 := sched.Next(t0)
	t2 := sched.Next(t1)
	interval := t2.Sub(t1)
	if interval <= 0 {
		return 0, fmt.Errorf("sync_schedule %q has no interval", schedule)
	}
	return 2*interval + 15*time.Minute, nil
}

// CheckStale notifies when a connection has gone stale and again when it recovers. State lives in
// the settings table so a restart or a second instance does not repeat the alert. worker==nil
// checks all connections (the default instance does this, so a dead worker is noticed).
// It returns the connections that are stale right now.
func CheckStale(ctx context.Context, st *store.Store, n *notify.Notifier, staleAfter time.Duration, worker *string) ([]store.StaleConn, error) {
	stale, err := st.StaleConnections(ctx, time.Now().Add(-staleAfter), worker)
	if err != nil {
		return nil, err
	}
	flagged, err := st.SettingKeysWithPrefix(ctx, staleKeyPrefix)
	if err != nil {
		return nil, err
	}
	isFlagged := map[string]bool{}
	for _, k := range flagged {
		isFlagged[k[len(staleKeyPrefix):]] = true
	}
	nowStale := map[string]bool{}
	for _, c := range stale {
		nowStale[c.ID] = true
		if isFlagged[c.ID] {
			continue
		}
		since := "never"
		if !c.LastOK.IsZero() {
			since = c.LastOK.UTC().Format(time.RFC3339)
		}
		where := "default instance"
		if c.Worker != "" {
			where = "worker " + c.Worker
		}
		n.Send(ctx, notify.Event{Type: notify.SyncStale, Severity: "error", Cloud: c.Cloud,
			Title: "Sync is stale: " + c.Name,
			Text: fmt.Sprintf("No successful sync since %s (limit %s). Owner: %s. Check the sync health panel or `finops connections test %s`.",
				since, staleAfter.Round(time.Minute), where, c.Name),
			Data: map[string]any{"connection": c.Name, "last_ok": since}})
		if err := st.SetSetting(ctx, staleKeyPrefix+c.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
			return stale, err
		}
	}
	// recovered: flagged earlier, within the checked scope, no longer stale
	inScope := map[string]string{}
	if worker == nil {
		all, err := st.ListConnections(ctx, "read", false)
		if err != nil {
			return stale, err
		}
		for _, c := range all {
			inScope[c.ID] = c.Name
		}
	} else {
		all, err := st.ListConnections(ctx, "read", false)
		if err != nil {
			return stale, err
		}
		for _, c := range all {
			if c.Worker == *worker {
				inScope[c.ID] = c.Name
			}
		}
	}
	for id := range isFlagged {
		if nowStale[id] {
			continue
		}
		name, known := inScope[id]
		if !known {
			if worker == nil { // connection was deleted: drop its flag silently
				_ = st.DeleteSetting(ctx, staleKeyPrefix+id)
			}
			continue
		}
		n.Send(ctx, notify.Event{Type: notify.SyncRecovered, Severity: "info",
			Title: "Sync recovered: " + name, Text: "A successful sync completed.", Data: map[string]any{"connection": name}})
		if err := st.DeleteSetting(ctx, staleKeyPrefix+id); err != nil {
			return stale, err
		}
	}
	return stale, nil
}
