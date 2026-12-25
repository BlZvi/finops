package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/internal/allocation"
	"github.com/BlZvi/finops-dashboard/internal/dashboard"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

func reportLoader(st *store.Store, worker string) dashboard.Loader {
	return func(ctx context.Context) (allocation.Report, error) {
		if st == nil {
			return allocation.Demo(time.Now()), nil
		}
		return allocation.Load(ctx, st, worker, time.Now())
	}
}

func loadSnapshot(path string) (*fleet.Snapshot, error) {
	if path == "" {
		return nil, nil
	}
	var s fleet.Snapshot
	if err := readJSON(path, &s); err != nil {
		return nil, err
	}
	if err := s.Prepare(nil); err != nil {
		return nil, err
	}
	return &s, nil
}

func inventoryDashboard(st *store.Store, worker string, snapshot *fleet.Snapshot) http.Handler {
	return dashboard.WithInventory(reportLoader(st, worker), func(ctx context.Context, now time.Time, p allocation.Period) (allocation.History, error) {
		if st == nil {
			return allocation.DemoHistory(now, p), nil
		}
		return allocation.LoadHistory(ctx, st, worker, now, p)
	}, snapshot)
}

func csvDashboard(path string) (http.Handler, error) {
	return csvWithInventory(path, nil)
}
func csvWithInventory(path string, snapshot *fleet.Snapshot) (http.Handler, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	charges, err := fleet.BillingFile(f)
	if err != nil {
		return nil, err
	}
	return dashboard.WithInventory(func(context.Context) (allocation.Report, error) {
		r := allocation.Build(time.Now(), charges)
		r.CSV = true
		return r, nil
	}, func(_ context.Context, _ time.Time, p allocation.Period) (allocation.History, error) {
		h := allocation.BuildHistory(p, charges)
		h.CSV = true
		return h, nil
	}, snapshot), nil
}

func dashboardCmd() *cobra.Command {
	var addr, worker, csvPath, inventoryPath string
	var demo bool
	cmd := &cobra.Command{Use: "dashboard", Short: "Read-only billing trends and cost-to-expiry dashboard (no cloud calls)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		var handler http.Handler
		snapshot, err := loadSnapshot(inventoryPath)
		if err != nil {
			return err
		}
		if snapshot == nil && demo {
			s := fleet.Demo(time.Now())
			if err := s.Prepare(nil); err != nil {
				return err
			}
			snapshot = &s
		}
		switch {
		case csvPath != "":
			h, err := csvWithInventory(csvPath, snapshot)
			if err != nil {
				return err
			}
			handler = h
		case demo:
			handler = inventoryDashboard(nil, "", snapshot)
		case snapshot != nil && os.Getenv(store.DatabaseURLEnv) == "" && worker == "":
			handler = dashboard.WithInventory(func(context.Context) (allocation.Report, error) { return allocation.Build(time.Now(), nil), nil }, func(_ context.Context, _ time.Time, p allocation.Period) (allocation.History, error) {
				return allocation.BuildHistory(p, nil), nil
			}, snapshot)
		default:
			s, err := openStore(ctx)
			if err != nil {
				return err
			}
			defer s.Close()
			handler = inventoryDashboard(s, worker, snapshot)
		}
		srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
		go func() {
			<-ctx.Done()
			sc, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_ = srv.Shutdown(sc)
		}()
		log.Printf("cost dashboard at http://%s (demo=%t)", addr, demo)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8080", "HTTP address (no built-in authentication)")
	cmd.Flags().StringVar(&worker, "worker", "", "limit to this worker")
	cmd.Flags().BoolVar(&demo, "demo", false, "use offline example charges, no database required")
	cmd.Flags().StringVar(&csvPath, "billing-csv", "", "read daily net charges from a local CSV at startup")
	cmd.Flags().StringVar(&inventoryPath, "inventory", "", "named inventory snapshot from finops inventory")
	cmd.MarkFlagsMutuallyExclusive("billing-csv", "demo")
	cmd.MarkFlagsMutuallyExclusive("billing-csv", "worker")
	return cmd
}

func digestCmd() *cobra.Command {
	var worker, channel string
	var demo bool
	cmd := &cobra.Command{Use: "digest", Short: "Preview the cost digest or explicitly send to a configured Slack bot channel", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if demo && channel != "" {
			return fmt.Errorf("demo digests are preview only")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
		defer cancel()
		var st *store.Store
		if !demo {
			s, err := openStore(ctx)
			if err != nil {
				return err
			}
			defer s.Close()
			st = s
		}
		r, err := reportLoader(st, worker)(ctx)
		if err != nil {
			return err
		}
		digest := allocation.Digest(r)
		if channel == "" {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), digest)
			return err
		}
		n, err := notify.Load(ctx, st)
		if err != nil {
			return err
		}
		for _, c := range n.Channels {
			if c.Name == channel && c.Kind == notify.KindSlackBot {
				return n.SendTo(ctx, channel, notify.Event{Type: notify.AllocationDigest, Severity: "info", Title: "Cloud costs by owner", Text: digest})
			}
		}
		return fmt.Errorf("no Slack bot channel named %q", channel)
	}}
	cmd.Flags().StringVar(&worker, "worker", "", "limit to this worker")
	cmd.Flags().StringVar(&channel, "send-to", "", "send to this stored slack_bot channel name")
	cmd.Flags().BoolVar(&demo, "demo", false, "preview offline example charges")
	return cmd
}
