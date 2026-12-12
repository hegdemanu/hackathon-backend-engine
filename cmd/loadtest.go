package cmd

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"runtime/pprof"

	"github.com/hegdemanu/hackathon-backend/internal/loadtest"
	"github.com/hegdemanu/hackathon-backend/internal/obs"
	"github.com/spf13/cobra"
)

func init() {
	var cfg loadtest.Config
	var target float64
	var cpuprofile, pprofAddr string
	c := &cobra.Command{
		Use:   "loadtest",
		Short: "Measure the stream evaluator at scale and project to a target user count",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cpuprofile != "" {
				f, err := os.Create(cpuprofile)
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				if err := pprof.StartCPUProfile(f); err != nil {
					return err
				}
				defer pprof.StopCPUProfile()
			}
			if pprofAddr != "" {
				go servePprof(pprofAddr)
			}
			rep, err := loadtest.Run(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			printReport(rep, loadtest.Project(rep, target, 32<<30))
			return nil
		},
	}
	f := c.Flags()
	f.IntVar(&cfg.Users, "users", 100_000, "simulated users")
	f.IntVar(&cfg.RulesPerUser, "rules-per-user", 5, "rules per user")
	f.IntVar(&cfg.Symbols, "symbols", 5_000, "distinct symbols")
	f.IntVar(&cfg.Ticks, "ticks", 200_000, "ticks to push after warm-up")
	f.IntVar(&cfg.Producers, "producers", runtime.NumCPU(), "goroutines offering ticks")
	f.IntVar(&cfg.Shards, "shards", defaultShards, "tick worker shards, as in serve")
	f.Float64Var(&cfg.Rate, "rate", 0, "ticks per second to offer, 0 for as fast as possible")
	f.Float64Var(&cfg.Volatility, "volatility", 0.001, "largest relative price move per tick")
	f.Float64Var(&cfg.HotShare, "hot-share", 0, "fraction of all rules on one symbol, which ticks in the normal mix")
	f.IntVar(&cfg.StormUsers, "storm-users", 0, "after the run, give this many users a rule that one tick fires for all")
	f.Float64Var(&target, "target-users", 1e9, "user count to project to")
	f.StringVar(&cpuprofile, "cpuprofile", "", "write a CPU profile here")
	f.StringVar(&pprofAddr, "pprof-addr", "", "serve /debug/pprof/ and /metrics here during the run, e.g. localhost:6060")
	root.AddCommand(c)
}

// servePprof exposes live profiles while the load test runs, for
// `go tool pprof http://<addr>/debug/pprof/profile` or the heap.
func servePprof(addr string) {
	srv := &http.Server{Addr: addr, Handler: obs.AdminHandler(true), ReadHeaderTimeout: defaultReadHeaderTimeout}
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("pprof listener", obs.KeyErr, err)
	}
}

func printReport(r *loadtest.Report, p loadtest.Projection) {
	fmt.Printf("engine: %d users, %d rules, %d symbols (%.0f rules per symbol), %d CPUs\n",
		r.Config.Users, r.Rules, r.Config.Symbols, r.RulesPerSymbol(), r.CPUs)
	fmt.Printf("index: built in %s, %.0f bytes per rule, heap %.1f MiB\n",
		r.BuildTime.Round(1e6), r.BytesPerRule, float64(r.HeapBytes)/(1<<20))
	fmt.Printf("warm-up: one tick per symbol fired %d alerts\n", r.WarmupAlerts)
	fmt.Printf("ticks: %d in %s = %.0f ticks/s, %.2fM rule-ticks/s, %d alerts saved\n",
		r.Config.Ticks, r.Elapsed.Round(1e6), r.TicksPerSecond(), r.RuleTicksPerSecond()/1e6, r.Alerts)
	fmt.Printf("latency, tick received to alerts saved: p50 %s, p99 %s, max %s\n", r.P50, r.P99, r.Max)
	if r.Config.StormUsers > 0 {
		fmt.Printf("storm alerts: %d\n", r.StormAlerts)
		fmt.Printf("storm latency, tick received to all %d alerts saved: %s\n", r.Config.StormUsers, r.StormLatency)
	}
	fmt.Printf("\nprojection to %.0f users = %.2g rules, symbols sharded across nodes:\n", p.TargetUsers, p.TargetRules)
	fmt.Printf("  memory: %.1f TiB of rule index = %.0f nodes at %.0f GiB of index each\n",
		p.IndexBytes/(1<<40), p.MemoryNodes, p.IndexPerNode/(1<<30))
	fmt.Printf("  cpu: every symbol ticking once a second = %.0f nodes like this one\n", p.CPUNodes)
	fmt.Printf("  about %.0f nodes; each runs this engine unchanged\n", p.Nodes())
}
