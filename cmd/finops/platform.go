package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pterm/pterm"
	"github.com/robfig/cron/v3"
	"github.com/spf13/cobra"

	"github.com/BlZvi/finops-dashboard/config"
	"github.com/BlZvi/finops-dashboard/internal/ai"
	"github.com/BlZvi/finops-dashboard/internal/collector"
	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/iam"
	"github.com/BlZvi/finops-dashboard/internal/notify"
	"github.com/BlZvi/finops-dashboard/internal/rules"
	"github.com/BlZvi/finops-dashboard/internal/store"
)

// platformCfg is the loaded config file (defaults applied) used by platform commands.
var platformCfg *config.Config

func loadPlatformConfig() (*config.Config, error) {
	if platformCfg != nil {
		return platformCfg, nil
	}
	if configFile == "" {
		c := &config.Config{}
		c.ApplyDefaults()
		platformCfg = c
	} else {
		c, err := config.LoadConfig(configFile)
		if err != nil {
			return nil, err
		}
		platformCfg = c
	}
	core.CostTagKeys = platformCfg.CostTagKeys
	return platformCfg, nil
}

func sigContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-ch; cancel() }()
	return ctx, cancel
}

func openStore(ctx context.Context) (*store.Store, error) { return store.Open(ctx) }

func platformCommands() []*cobra.Command {
	return []*cobra.Command{dbCmd(), connectionsCmd(), syncCmd(), serveCmd(), rulesCmd(), notifyCmd(), aiCmd(), iamCmd()}
}

func dbCmd() *cobra.Command {
	c := &cobra.Command{Use: "db", Short: "Database commands"}
	c.AddCommand(&cobra.Command{Use: "migrate", Short: "Apply migrations", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := st.Migrate(ctx); err != nil {
			return err
		}
		fmt.Println("migrations applied")
		return nil
	}})
	return c
}

// ---- connections

func connectionsCmd() *cobra.Command {
	c := &cobra.Command{Use: "connections", Short: "Manage cloud connections"}

	var add struct {
		cloud, name, method, mode string
		params, secrets           []string
		discover                  bool
		regions                   []string
		worker                    string
	}
	addC := &cobra.Command{Use: "add", Short: "Add or update a connection", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		f := connect.SpecFile{Cloud: add.cloud, Name: add.name, Method: add.method, Mode: add.mode, Discover: add.discover,
			Regions: add.regions, Worker: add.worker, Params: map[string]string{}, Secret: map[string]string{}}
		for _, p := range add.params {
			k, v, ok := strings.Cut(p, "=")
			if !ok {
				return fmt.Errorf("--param %q must be key=value", p)
			}
			f.Params[k] = v
		}
		for _, p := range add.secrets {
			k, v, ok := strings.Cut(p, "=")
			if !ok {
				return fmt.Errorf("--secret %q must be key=env:VAR or key=file:/path", p)
			}
			f.Secret[k] = v
		}
		return upsertSpecFiles(cmd.Context(), []connect.SpecFile{f})
	}}
	addC.Flags().StringVar(&add.cloud, "cloud", "", "aws|azure|gcp")
	addC.Flags().StringVar(&add.name, "name", "", "connection name")
	addC.Flags().StringVar(&add.method, "method", "", "auth method")
	addC.Flags().StringVar(&add.mode, "mode", "read", "read|write")
	addC.Flags().StringArrayVar(&add.params, "param", nil, "key=value (repeatable)")
	addC.Flags().StringArrayVar(&add.secrets, "secret", nil, "key=env:VAR|file:/path (repeatable)")
	addC.Flags().BoolVar(&add.discover, "discover", false, "discover accounts/subscriptions/projects")
	addC.Flags().StringSliceVar(&add.regions, "regions", nil, "regions")
	addC.Flags().StringVar(&add.worker, "worker", "", "run this read connection on `finops serve --worker NAME` instead of the default instance")
	_ = addC.MarkFlagRequired("cloud")
	_ = addC.MarkFlagRequired("name")
	_ = addC.MarkFlagRequired("method")

	var importFile string
	imp := &cobra.Command{Use: "import", Short: "Import connections from a config file", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadConfig(importFile)
		if err != nil {
			return err
		}
		return upsertSpecFiles(cmd.Context(), cfg.Connections)
	}}
	imp.Flags().StringVarP(&importFile, "file", "f", "", "config file")
	_ = imp.MarkFlagRequired("file")

	list := &cobra.Command{Use: "list", Short: "List connections", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		cs, err := st.ListConnections(ctx, "", false)
		if err != nil {
			return err
		}
		data := pterm.TableData{{"NAME", "CLOUD", "METHOD", "MODE", "DISCOVER", "ENABLED"}}
		for _, x := range cs {
			data = append(data, []string{x.Name, x.Cloud, x.Method, x.Mode, fmt.Sprint(x.Discover), fmt.Sprint(x.Enabled)})
		}
		return pterm.DefaultTable.WithHasHeader().WithData(data).Render()
	}}

	var testAll bool
	test := &cobra.Command{Use: "test [NAME]", Short: "Test connections", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		var cs []store.Connection
		switch {
		case testAll:
			cs, err = st.ListConnections(ctx, "", true)
		case len(args) == 1:
			var one store.Connection
			one, err = st.GetConnection(ctx, args[0])
			cs = []store.Connection{one}
		default:
			return fmt.Errorf("give a NAME or --all")
		}
		if err != nil {
			return err
		}
		failed := 0
		for _, x := range cs {
			if err := testConnection(ctx, st, x); err != nil {
				failed++
				pterm.Error.Printfln("✗ %s: %v", x.Name, err)
			} else {
				pterm.Success.Printfln("✓ %s", x.Name)
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d connection(s) failed", failed)
		}
		return nil
	}}
	test.Flags().BoolVar(&testAll, "all", false, "test every enabled connection")

	rm := &cobra.Command{Use: "rm NAME", Short: "Remove a connection", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		return st.DeleteConnection(ctx, args[0])
	}}
	c.AddCommand(addC, imp, list, test, rm)
	return c
}

func upsertSpecFiles(ctx context.Context, files []connect.SpecFile) error {
	if len(files) == 0 {
		return fmt.Errorf("no connections to import")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, f := range files {
		spec, err := f.Resolve()
		if err != nil {
			return err
		}
		row, err := connect.ToStore(spec)
		if err != nil {
			return err
		}
		if err := st.UpsertConnection(ctx, row); err != nil {
			return err
		}
		fmt.Printf("connection %s saved\n", spec.Name)
	}
	return nil
}

func testConnection(ctx context.Context, st *store.Store, c store.Connection) error {
	spec, err := connect.FromStore(c)
	if err != nil {
		return err
	}
	res, err := connect.Build(ctx, spec, connect.StoreResolver(st))
	if err != nil {
		return err
	}
	if len(res.Accounts) == 0 {
		return fmt.Errorf("no accounts reachable")
	}
	for _, w := range res.Warnings {
		pterm.Warning.Println(w)
	}
	a := res.Accounts[0]
	prov := res.Providers[a.ID]
	if _, err := prov.GetAccounts(ctx); err != nil {
		return fmt.Errorf("GetAccounts: %w", err)
	}
	if spec.Mode == "read" {
		cc, ok := prov.(core.CostCollector)
		if !ok {
			return fmt.Errorf("provider cannot collect costs")
		}
		y := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
		if _, err := cc.CollectDaily(ctx, a.ID, y, y); err != nil {
			return fmt.Errorf("1-day cost call on %s: %w", a.ID, err)
		}
		return nil
	}
	// write mode: dry read of existing budgets (no mutation)
	if _, err := prov.GetBudgets(ctx, a.ID); err != nil {
		return fmt.Errorf("budget read on %s: %w", a.ID, err)
	}
	return nil
}

// ---- sync / serve

func collectorOptions(cfg *config.Config, n *notify.Notifier) collector.Options {
	return collector.Options{Notifier: n}
}

func loadNotifier(ctx context.Context, st *store.Store) *notify.Notifier {
	n, err := notify.Load(ctx, st)
	if err != nil {
		log.Printf("notifications disabled: %v", err)
		return notify.New(nil)
	}
	return n
}

func syncCmd() *cobra.Command {
	var conn, worker string
	var days int
	c := &cobra.Command{Use: "sync", Short: "Collect costs, budgets and anomalies into the store", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		opts := collectorOptions(cfg, loadNotifier(ctx, st))
		opts.Connection, opts.Days, opts.Worker = conn, days, worker
		if err := collector.Run(ctx, st, opts); err != nil {
			return err
		}
		if worker == "" && conn == "" {
			if err := collector.SyncWriteAccounts(ctx, st); err != nil {
				pterm.Warning.Printfln("write connections: %v", err)
			}
		}
		return printSyncRuns(ctx, st)
	}}
	c.Flags().StringVar(&conn, "connection", "", "only this connection (any worker)")
	c.Flags().StringVar(&worker, "worker", "", "only connections pinned to this worker (default: unpinned ones)")
	c.Flags().IntVar(&days, "days", 90, "days to (re)collect")
	return c
}

func printSyncRuns(ctx context.Context, st *store.Store) error {
	rows, err := st.Pool.Query(ctx, `SELECT c.name, s.status, s.rows, coalesce(s.error,'') FROM
		(SELECT DISTINCT ON (connection_id) * FROM sync_runs ORDER BY connection_id, started_at DESC) s
		JOIN connections c ON c.id=s.connection_id ORDER BY c.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	data := pterm.TableData{{"CONNECTION", "STATUS", "ROWS", "NOTES"}}
	for rows.Next() {
		var n, s, e string
		var r int
		if err := rows.Scan(&n, &s, &r, &e); err != nil {
			return err
		}
		data = append(data, []string{n, s, fmt.Sprint(r), e})
	}
	return pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

func serveCmd() *cobra.Command {
	var addr, worker string
	c := &cobra.Command{Use: "serve", Short: "Run scheduled sync, rule reconciliation and report exports (--worker: sync only)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		// Idempotent; goose serializes concurrent migrators with its own lock table.
		if err := st.Migrate(ctx); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
		n := loadNotifier(ctx, st)
		eng := &rules.Engine{Store: st, Notifier: n}

		// A worker only syncs the read connections pinned to it. The default instance also
		// registers write accounts, reconciles rules and runs report exports.
		cycle := func() {
			opts := collectorOptions(cfg, n)
			opts.Days = 0
			opts.Worker = worker
			if err := collector.Run(ctx, st, opts); err != nil {
				log.Printf("sync: %v", err)
			}
			if worker != "" {
				return
			}
			if err := collector.SyncWriteAccounts(ctx, st); err != nil {
				log.Printf("write connections: %v", err)
			}
			eng.Reconcile(ctx)
		}
		cr := cron.New()
		if _, err := cr.AddFunc(cfg.SyncSchedule, cycle); err != nil {
			return fmt.Errorf("sync_schedule %q: %w", cfg.SyncSchedule, err)
		}
		if worker == "" {
			if err := eng.ScheduleReports(ctx, cr); err != nil {
				return err
			}
		}
		cr.Start()
		defer cr.Stop()

		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			out := map[string]string{"db": "ok", "last_sync": ""}
			if err := st.Pool.Ping(r.Context()); err != nil {
				out["db"] = err.Error()
				w.WriteHeader(http.StatusServiceUnavailable)
			} else if t, err := st.LastSync(r.Context()); err == nil && !t.IsZero() {
				out["last_sync"] = t.UTC().Format(time.RFC3339)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
		srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			sc, c2 := context.WithTimeout(context.Background(), 5*time.Second)
			defer c2()
			_ = srv.Shutdown(sc)
		}()
		// first cycle at startup so a fresh deployment has data
		go cycle()
		role := "default instance"
		if worker != "" {
			role = "worker " + worker
		}
		log.Printf("serve: %s, sync schedule %q, health on %s", role, cfg.SyncSchedule, addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}}
	c.Flags().StringVar(&addr, "addr", ":8080", "health endpoint address")
	c.Flags().StringVar(&worker, "worker", "", "run as a sync-only worker for connections pinned to NAME")
	return c
}

// ---- rules

func rulesCmd() *cobra.Command {
	c := &cobra.Command{Use: "rules", Short: "Manage budgets, anomaly monitors and report exports"}
	var file string
	withEngine := func(fn func(ctx context.Context, e *rules.Engine, args []string) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			if _, err := loadPlatformConfig(); err != nil {
				return err
			}
			ctx, cancel := sigContext()
			defer cancel()
			st, err := openStore(ctx)
			if err != nil {
				return err
			}
			defer st.Close()
			return fn(ctx, &rules.Engine{Store: st, Notifier: loadNotifier(ctx, st)}, args)
		}
	}
	plan := &cobra.Command{Use: "plan", Short: "Show what apply would do", Args: cobra.NoArgs, RunE: withEngine(func(ctx context.Context, e *rules.Engine, _ []string) error {
		r, err := rules.Load(file)
		if err != nil {
			return err
		}
		rows, err := e.Plan(ctx, r)
		if err != nil {
			return err
		}
		fmt.Print(rules.FormatPlan(rows))
		return nil
	})}
	apply := &cobra.Command{Use: "apply", Short: "Upsert and apply a rule", Args: cobra.NoArgs, RunE: withEngine(func(ctx context.Context, e *rules.Engine, _ []string) error {
		r, err := rules.Load(file)
		if err != nil {
			return err
		}
		rows, err := e.Apply(ctx, r)
		if err != nil {
			return err
		}
		fmt.Print(rules.FormatPlan(rows))
		return nil
	})}
	for _, x := range []*cobra.Command{plan, apply} {
		x.Flags().StringVarP(&file, "file", "f", "", "rule file (YAML/JSON)")
		_ = x.MarkFlagRequired("file")
	}
	list := &cobra.Command{Use: "list", Short: "List rules", Args: cobra.NoArgs, RunE: withEngine(func(ctx context.Context, e *rules.Engine, _ []string) error {
		rs, err := e.Store.ListRules(ctx)
		if err != nil {
			return err
		}
		data := pterm.TableData{{"NAME", "KIND", "ENABLED", "APPLICATIONS"}}
		for _, r := range rs {
			apps, _ := e.Store.ListApplications(ctx, r.ID)
			var parts []string
			for _, a := range apps {
				parts = append(parts, fmt.Sprintf("%s/%s:%s", a.Cloud, a.AccountID, a.Status))
			}
			data = append(data, []string{r.Name, r.Kind, fmt.Sprint(r.Enabled), strings.Join(parts, " ")})
		}
		return pterm.DefaultTable.WithHasHeader().WithData(data).Render()
	})}
	rm := &cobra.Command{Use: "rm NAME", Short: "Delete cloud resources, then the rule", Args: cobra.ExactArgs(1), RunE: withEngine(func(ctx context.Context, e *rules.Engine, args []string) error {
		return e.Remove(ctx, args[0])
	})}
	run := &cobra.Command{Use: "run NAME", Short: "Run a report_export rule now", Args: cobra.ExactArgs(1), RunE: withEngine(func(ctx context.Context, e *rules.Engine, args []string) error {
		rows, err := e.RunReport(ctx, args[0])
		if err != nil {
			return err
		}
		fmt.Print(rules.FormatPlan(rows))
		return nil
	})}
	c.AddCommand(plan, apply, list, rm, run)
	return c
}

// ---- notify

func notifyCmd() *cobra.Command {
	c := &cobra.Command{Use: "notify", Short: "Manage notification channels"}
	var name, kind, events, secret, channel, url string
	add := &cobra.Command{Use: "add", Short: "Add or update a channel", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		var evs []string
		if events != "" {
			evs = strings.Split(events, ",")
		}
		return notify.Add(ctx, st, name, kind, evs, secret, channel, url)
	}}
	add.Flags().StringVar(&name, "name", "", "channel name")
	add.Flags().StringVar(&kind, "kind", "", "slack_webhook|slack_bot|webhook")
	add.Flags().StringVar(&events, "events", "", "comma-separated event types (empty = all)")
	add.Flags().StringVar(&secret, "secret", "", "env:VAR or file:/path (webhook URL, bot token, or HMAC secret)")
	add.Flags().StringVar(&channel, "channel", "", "slack_bot channel, e.g. #finops")
	add.Flags().StringVar(&url, "url", "", "webhook endpoint (kind webhook)")
	for _, f := range []string{"name", "kind", "secret"} {
		_ = add.MarkFlagRequired(f)
	}
	list := &cobra.Command{Use: "list", Short: "List channels", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		cs, err := st.ListChannels(ctx)
		if err != nil {
			return err
		}
		data := pterm.TableData{{"NAME", "KIND", "EVENTS"}}
		for _, x := range cs {
			ev := strings.Join(x.Events, ",")
			if ev == "" {
				ev = "(all)"
			}
			data = append(data, []string{x.Name, x.Kind, ev})
		}
		return pterm.DefaultTable.WithHasHeader().WithData(data).Render()
	}}
	test := &cobra.Command{Use: "test NAME", Short: "Send a test event", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		n, err := notify.Load(ctx, st)
		if err != nil {
			return err
		}
		return n.SendTo(ctx, args[0], notify.Event{Type: notify.AIAnswer, Severity: "info", Title: "finops test notification",
			Text: "If you can read this, the channel works."})
	}}
	var impFile string
	imp := &cobra.Command{Use: "import", Short: "Import [[notify]] channels from a config file", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.LoadConfig(impFile)
		if err != nil {
			return err
		}
		ctx, cancel := sigContext()
		defer cancel()
		st, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, n := range cfg.Notify {
			if err := notify.Add(ctx, st, n.Name, n.Kind, n.Events, n.Secret, n.Channel, n.URL); err != nil {
				return fmt.Errorf("channel %s: %w", n.Name, err)
			}
			fmt.Printf("channel %s saved\n", n.Name)
		}
		return nil
	}}
	imp.Flags().StringVarP(&impFile, "file", "f", "", "config file")
	_ = imp.MarkFlagRequired("file")
	c.AddCommand(add, list, test, imp)
	return c
}

// slackViaNotify delivers a message through an ad-hoc slack_bot channel (SLACK_BOT_TOKEN).
func slackViaNotify(ctx context.Context, channel string, ev notify.Event) error {
	tok := os.Getenv("SLACK_BOT_TOKEN")
	if tok == "" {
		return fmt.Errorf("SLACK_BOT_TOKEN not set")
	}
	n := notify.New([]notify.Channel{{Name: "cli", Kind: notify.KindSlackBot, Secret: tok, Channel: channel}})
	return n.SendTo(ctx, "cli", ev)
}

// ---- ai

func aiCmd() *cobra.Command {
	c := &cobra.Command{Use: "ai", Short: "AI cost research"}
	var notifyCh, model string
	ask := &cobra.Command{Use: "ask QUESTION", Short: "Ask a question about collected cost data", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadPlatformConfig()
		if err != nil {
			return err
		}
		if cfg.AI.Provider == "" {
			return fmt.Errorf("ai.provider not configured")
		}
		if model == "" {
			model = cfg.AI.Model
		}
		if model == "" {
			return fmt.Errorf("ai.model not configured (or pass --model)")
		}
		ctx, cancel := sigContext()
		defer cancel()
		var m ai.Model
		switch cfg.AI.Provider {
		case "openai":
			m = ai.NewOpenAI(cfg.AI.BaseURL, model, os.Getenv("OPENAI_API_KEY"))
		case "anthropic":
			m = ai.NewAnthropic(model, os.Getenv("ANTHROPIC_API_KEY"))
		case "vertex_anthropic":
			vm, err := ai.NewAnthropicVertex(ctx, cfg.AI.Location, cfg.AI.Project, model)
			if err != nil {
				return err
			}
			m = vm
		case "vertex_gemini":
			vm, err := ai.NewGeminiVertex(ctx, cfg.AI.Location, cfg.AI.Project, model)
			if err != nil {
				return err
			}
			m = vm
		default:
			return fmt.Errorf("ai.provider must be openai, anthropic, vertex_anthropic or vertex_gemini, got %q", cfg.AI.Provider)
		}
		ro, err := store.OpenEnv(ctx, store.AIDatabaseURLEnv)
		if err != nil {
			return err
		}
		defer ro.Close()
		rw, err := openStore(ctx)
		if err != nil {
			return err
		}
		defer rw.Close()
		res, err := ai.Ask(ctx, m, &ai.DBTools{Pool: ro.Pool}, ai.SystemPrompt, args[0])
		if err != nil {
			return err
		}
		if err := rw.SaveAIRun(ctx, args[0], m.Name(), res.Answer, res.Log); err != nil {
			pterm.Warning.Printfln("could not save ai_runs: %v", err)
		}
		pterm.DefaultSection.Println("Answer")
		fmt.Println(res.Answer)
		if notifyCh != "" {
			n, err := notify.Load(ctx, rw)
			if err != nil {
				return err
			}
			return n.SendTo(ctx, notifyCh, notify.Event{Type: notify.AIAnswer, Title: "AI answer: " + args[0], Text: res.Answer})
		}
		return nil
	}}
	ask.Flags().StringVar(&notifyCh, "notify", "", "notification channel to post the answer to")
	ask.Flags().StringVar(&model, "model", "", "model override")
	c.AddCommand(ask)
	return c
}

// ---- iam

func iamCmd() *cobra.Command {
	c := &cobra.Command{Use: "iam", Short: "Least-privilege role templates"}
	var cloud, mode, format string
	var org bool
	render := &cobra.Command{Use: "render", Short: "Print the reader/writer policy", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		out, err := iam.Render(cloud, mode, format, org)
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil
	}}
	render.Flags().StringVar(&cloud, "cloud", "", "aws|azure|gcp")
	render.Flags().StringVar(&mode, "mode", "read", "read|write")
	render.Flags().StringVar(&format, "format", "json", "json|terraform")
	render.Flags().BoolVar(&org, "include-organizations", false, "aws read: add organizations:ListAccounts")
	_ = render.MarkFlagRequired("cloud")
	c.AddCommand(render)
	return c
}
