package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/TheCrazyGM/he-witness-watchdog/internal/config"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/notify"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/rpc"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/service"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/state"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/watchdog"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/witness"
)

var version = "dev"

func main() {
	var (
		configEnv   string
		dryRun      bool
		showStatus  bool
		testWebhook bool
		daemonMode  bool
		interval    time.Duration
		showVersion bool
	)

	flag.StringVar(&configEnv, "config-env", "", "Path to watchdog env file (default: ~/.config/he-watchdog/env)")
	flag.BoolVar(&dryRun, "dry-run", false, "Run all checks without broadcasting or mutating state")
	flag.BoolVar(&showStatus, "status", false, "Print current witness & sync status and exit")
	flag.BoolVar(&testWebhook, "test-webhook", false, "Send a test Discord webhook notification and exit")
	flag.BoolVar(&daemonMode, "daemon", false, "Run continuously on a fixed interval (for PM2/Docker/foreground)")
	flag.DurationVar(&interval, "interval", 2*time.Minute, "Polling interval when running with --daemon")
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Printf("he-watchdog %s\n", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load(configEnv)
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	svcChecker, err := service.NewChecker(cfg.ProcessManager, cfg.SystemdScope, cfg.PM2Bin)
	if err != nil {
		logger.Error("failed to configure process manager", "error", err)
		os.Exit(1)
	}

	discord := notify.NewDiscord(cfg.DiscordWebhookURL)

	if testWebhook {
		if cfg.DiscordWebhookURL == "" {
			logger.Error("DISCORD_WEBHOOK_URL is not configured")
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := discord.Send(
			ctx,
			fmt.Sprintf("HE Witness Watchdog Connected (%s)", cfg.Account),
			"Test notification from `he-watchdog --test-webhook`. Event alerts are wired up and ready.",
			notify.ColorGreen,
			[]notify.EmbedField{
				{Name: "Witness", Value: cfg.Account, Inline: true},
				{Name: "Service", Value: svcChecker.Describe(cfg.EngineService), Inline: true},
			},
		)
		if err != nil {
			logger.Error("test webhook failed", "error", err)
			os.Exit(1)
		}
		logger.Info("test Discord webhook sent successfully")
		return
	}

	wd := &watchdog.Watchdog{
		Cfg:         cfg,
		Service:     svcChecker,
		RPC:         rpc.NewClient(5 * time.Second),
		Broadcaster: witness.NewBroadcaster(cfg),
		Notifier:    discord,
		Store:       &state.Store{Path: cfg.StateFile},
		Logger:      logger,
	}

	if showStatus {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		snap, err := wd.Inspect(ctx)
		if err != nil {
			logger.Error("status check failed", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Witness:         %s\n", cfg.Account)
		fmt.Printf("Paused:          %v (%s)\n", snap.Paused, cfg.PauseFile)
		fmt.Printf("Service active:  %v (%s)\n", snap.ServiceActive, svcChecker.Describe(cfg.EngineService))
		fmt.Printf("On-chain status: enabled=%v (missedInARow=%d)\n", snap.WitnessEnabled, snap.MissedInARow)
		fmt.Printf("Node version:    %s\n", snap.NodeVersion)
		fmt.Printf("Blocks:          local=%d ref=%d lag=%d (ref=%s)\n", snap.LocalBlock, snap.RefBlock, snap.LagBlocks, snap.RefURL)
		fmt.Printf("Hash matches:    %v\n", snap.HashMatches)
		fmt.Printf("Watchdog state:  healthyStreak=%d/%d dailyRegistrations=%d/%d\n",
			snap.HealthyStreak, cfg.RequiredHealthyTicks, snap.DailyCount, cfg.MaxDailyRegistrations)
		return
	}

	if daemonMode {
		if interval <= 0 {
			logger.Error("--interval must be positive", "interval", interval)
			os.Exit(1)
		}
		runDaemon(wd, logger, interval, dryRun)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := wd.Run(ctx, dryRun); err != nil {
		logger.Error("watchdog run failed", "error", err)
		os.Exit(1)
	}
}

func runDaemon(wd *watchdog.Watchdog, logger *slog.Logger, interval time.Duration, dryRun bool) {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("starting watchdog daemon",
		"account", wd.Cfg.Account,
		"process_manager", wd.Cfg.ProcessManager,
		"interval", interval.String(),
		"dry_run", dryRun,
	)

	runTick := func() {
		tickCtx, cancel := context.WithTimeout(sigCtx, 30*time.Second)
		defer cancel()
		if err := wd.Run(tickCtx, dryRun); err != nil {
			logger.Error("watchdog tick failed", "error", err)
		}
	}

	runTick()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-sigCtx.Done():
			logger.Info("watchdog daemon shutting down cleanly")
			return
		case <-ticker.C:
			runTick()
		}
	}
}
