package watchdog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/TheCrazyGM/he-witness-watchdog/internal/config"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/notify"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/rpc"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/state"
)

// ServiceChecker checks if the local systemd witness unit is active.
type ServiceChecker interface {
	IsActive(ctx context.Context, service string) (bool, error)
}

// RPCClient is the subset of internal/rpc.Client needed by the watchdog.
type RPCClient interface {
	GetStatus(ctx context.Context, baseURL string) (*rpc.Status, error)
	GetBlockInfo(ctx context.Context, baseURL string, blockNumber int64) (*rpc.BlockInfo, error)
	GetWitness(ctx context.Context, baseURL, account string) (*rpc.WitnessRecord, error)
	FirstHealthyRef(ctx context.Context, refURLs []string) (string, *rpc.Status, error)
}

// Broadcaster broadcasts witnesses.register.
type Broadcaster interface {
	Register(ctx context.Context) (string, error)
}

// Notifier sends event alerts (e.g. Discord).
type Notifier interface {
	Send(ctx context.Context, title, description string, color int, fields []notify.EmbedField) error
}

// StateStore loads and saves persistent watchdog state.
type StateStore interface {
	Load() (*state.State, error)
	Save(*state.State) error
}

// Snapshot summarizes current node and witness health for --status output.
type Snapshot struct {
	Paused         bool
	ServiceActive  bool
	WitnessEnabled bool
	MissedInARow   int
	LocalBlock     int64
	RefBlock       int64
	LagBlocks      int64
	RefURL         string
	HashMatches    bool
	HealthyStreak  int
	DailyCount     int
	NodeVersion    string
}

// Watchdog coordinates health checks, guardrails, and witness re-registration.
type Watchdog struct {
	Cfg         *config.Config
	Service     ServiceChecker
	RPC         RPCClient
	Broadcaster Broadcaster
	Notifier    Notifier
	Store       StateStore
	Logger      *slog.Logger
	Now         func() time.Time
}

// Inspect gathers a read-only Snapshot without mutating state or broadcasting.
func (w *Watchdog) Inspect(ctx context.Context) (*Snapshot, error) {
	now := w.now()
	snap := &Snapshot{
		Paused: w.isPaused(),
	}

	active, err := w.Service.IsActive(ctx, w.Cfg.EngineService)
	if err != nil {
		return nil, fmt.Errorf("check systemd service %s: %w", w.Cfg.EngineService, err)
	}
	snap.ServiceActive = active

	st, err := w.Store.Load()
	if err != nil {
		return nil, err
	}
	st.PruneOldRegistrations(now)
	snap.HealthyStreak = st.ConsecutiveHealthyTicks
	snap.DailyCount = len(st.RegistrationTimes)

	refURL, refStatus, err := w.RPC.FirstHealthyRef(ctx, w.Cfg.RefRPCURLs)
	if err != nil {
		return nil, err
	}
	snap.RefURL = refURL
	snap.RefBlock = refStatus.LastBlockNumber

	wit, err := w.RPC.GetWitness(ctx, refURL, w.Cfg.Account)
	if err != nil {
		return nil, err
	}
	snap.WitnessEnabled = wit.Enabled
	snap.MissedInARow = wit.MissedRoundsInARow

	if active {
		localStatus, err := w.RPC.GetStatus(ctx, w.Cfg.LocalRPCURL)
		if err != nil {
			return nil, fmt.Errorf("local RPC getStatus: %w", err)
		}
		snap.LocalBlock = localStatus.LastBlockNumber
		snap.NodeVersion = localStatus.SSCNodeVersion
		snap.LagBlocks = max(refStatus.LastBlockNumber-localStatus.LastBlockNumber, 0)

		refBlock, err := w.RPC.GetBlockInfo(ctx, refURL, localStatus.LastBlockNumber)
		if err == nil && refBlock.Hash == localStatus.LastHash {
			snap.HashMatches = true
		}
	}

	return snap, nil
}

// Run executes one watchdog tick. If dryRun is true, no transaction is broadcast and state is not modified.
func (w *Watchdog) Run(ctx context.Context, dryRun bool) error {
	now := w.now()

	if w.isPaused() {
		w.Logger.Info("watchdog paused via pause file, skipping", "pause_file", w.Cfg.PauseFile)
		return nil
	}

	st, err := w.Store.Load()
	if err != nil {
		return err
	}
	st.PruneOldRegistrations(now)

	saveIfLive := func() error {
		if dryRun {
			return nil
		}
		return w.Store.Save(st)
	}

	active, err := w.Service.IsActive(ctx, w.Cfg.EngineService)
	if err != nil {
		return fmt.Errorf("check systemd service %s: %w", w.Cfg.EngineService, err)
	}
	if !active {
		w.Logger.Info("engine service is not active, resetting streak", "service", w.Cfg.EngineService)
		st.ConsecutiveHealthyTicks = 0
		return saveIfLive()
	}

	refURL, refStatus, err := w.RPC.FirstHealthyRef(ctx, w.Cfg.RefRPCURLs)
	if err != nil {
		return err
	}

	wit, err := w.RPC.GetWitness(ctx, refURL, w.Cfg.Account)
	if err != nil {
		return err
	}

	if wit.Enabled {
		if st.ConsecutiveHealthyTicks != 0 || st.LastForkAlertHash != "" || st.CircuitBreakerAlerted || st.DisabledAlerted {
			st.ConsecutiveHealthyTicks = 0
			st.LastForkAlertHash = ""
			st.CircuitBreakerAlerted = false
			st.DisabledAlerted = false
			if err := saveIfLive(); err != nil {
				return err
			}
		}
		w.Logger.Info("witness already enabled, nothing to do",
			"account", w.Cfg.Account,
			"missed_in_a_row", wit.MissedRoundsInARow,
			"ref", refURL,
		)
		return nil
	}

	localStatus, err := w.RPC.GetStatus(ctx, w.Cfg.LocalRPCURL)
	if err != nil {
		st.ConsecutiveHealthyTicks = 0
		_ = saveIfLive()
		return fmt.Errorf("local RPC getStatus: %w", err)
	}

	lag := refStatus.LastBlockNumber - localStatus.LastBlockNumber
	if !dryRun && !st.DisabledAlerted {
		st.DisabledAlerted = true
		_ = w.Store.Save(st)
		if err := w.Notifier.Send(
			ctx,
			fmt.Sprintf("Witness Disabled Detected: %s", w.Cfg.Account),
			"Witness is disabled on-chain. Watchdog will automatically re-register once caught up and hash-verified.",
			notify.ColorRed,
			[]notify.EmbedField{
				{Name: "Account", Value: w.Cfg.Account, Inline: true},
				{Name: "Block Height", Value: fmt.Sprintf("%d (lag %d)", localStatus.LastBlockNumber, max(0, lag)), Inline: true},
				{Name: "Missed In A Row", Value: fmt.Sprintf("%d", wit.MissedRoundsInARow), Inline: true},
				{Name: "Reference", Value: refURL, Inline: false},
			},
		); err != nil {
			w.Logger.Warn("failed to send Discord disabled alert", "error", err)
		}
	}

	if lag > w.Cfg.MaxLagBlocks {
		w.Logger.Info("witness disabled and still catching up",
			"account", w.Cfg.Account,
			"local_block", localStatus.LastBlockNumber,
			"ref_block", refStatus.LastBlockNumber,
			"lag_blocks", lag,
		)
		st.ConsecutiveHealthyTicks = 0
		return saveIfLive()
	}

	// Fork check: verify local lastHash matches reference node at the exact same sidechain block height.
	refBlock, err := w.RPC.GetBlockInfo(ctx, refURL, localStatus.LastBlockNumber)
	if err != nil {
		// If our local node is 1 block ahead of ref, fall back to checking ref's tip against our local node.
		if localStatus.LastBlockNumber > refStatus.LastBlockNumber {
			localAtRef, localErr := w.RPC.GetBlockInfo(ctx, w.Cfg.LocalRPCURL, refStatus.LastBlockNumber)
			if localErr != nil {
				st.ConsecutiveHealthyTicks = 0
				_ = saveIfLive()
				return fmt.Errorf("verify local block %d against ref tip: %w", refStatus.LastBlockNumber, localErr)
			}
			if localAtRef.Hash != refStatus.LastHash {
				return w.handleFork(ctx, st, dryRun, refStatus.LastBlockNumber, localAtRef.Hash, refStatus.LastHash, refURL)
			}
		} else {
			st.ConsecutiveHealthyTicks = 0
			_ = saveIfLive()
			return fmt.Errorf("fetch ref block %d for hash check: %w", localStatus.LastBlockNumber, err)
		}
	} else if localStatus.LastHash != refBlock.Hash {
		return w.handleFork(ctx, st, dryRun, localStatus.LastBlockNumber, localStatus.LastHash, refBlock.Hash, refURL)
	}

	// Node is synced and hash matches!
	st.LastForkAlertHash = ""
	st.ConsecutiveHealthyTicks++

	if st.ConsecutiveHealthyTicks < w.Cfg.RequiredHealthyTicks {
		w.Logger.Info("witness disabled, synced & hash matches; waiting for hysteresis streak",
			"streak", st.ConsecutiveHealthyTicks,
			"required", w.Cfg.RequiredHealthyTicks,
			"block", localStatus.LastBlockNumber,
		)
		return saveIfLive()
	}

	// Circuit breaker: cooldown check.
	if lastReg, ok := st.LastRegistration(); ok && now.Sub(lastReg) < w.Cfg.Cooldown {
		remaining := (w.Cfg.Cooldown - now.Sub(lastReg)).Round(time.Second)
		w.Logger.Warn("re-registration blocked by cooldown", "remaining", remaining.String())
		return saveIfLive()
	}

	// Circuit breaker: rolling 24h cap.
	if len(st.RegistrationTimes) >= w.Cfg.MaxDailyRegistrations {
		w.Logger.Error("re-registration blocked by 24h circuit breaker",
			"daily_registrations", len(st.RegistrationTimes),
			"max_daily", w.Cfg.MaxDailyRegistrations,
		)
		if !dryRun && !st.CircuitBreakerAlerted {
			st.CircuitBreakerAlerted = true
			_ = w.Store.Save(st)
			_ = w.Notifier.Send(
				ctx,
				fmt.Sprintf("Circuit Breaker Tripped: %s", w.Cfg.Account),
				"Witness is disabled again, but the 24-hour auto-registration cap has been reached. Manual investigation required.",
				notify.ColorAmber,
				[]notify.EmbedField{
					{Name: "Account", Value: w.Cfg.Account, Inline: true},
					{Name: "24h Auto-Enables", Value: fmt.Sprintf("%d / %d", len(st.RegistrationTimes), w.Cfg.MaxDailyRegistrations), Inline: true},
					{Name: "Block Height", Value: fmt.Sprintf("%d", localStatus.LastBlockNumber), Inline: true},
				},
			)
		}
		return nil
	}

	if dryRun {
		w.Logger.Info("[DRY-RUN] would broadcast witnesses.register (enabled: true)",
			"account", w.Cfg.Account,
			"block", localStatus.LastBlockNumber,
			"lag_blocks", lag,
			"streak", st.ConsecutiveHealthyTicks,
		)
		return nil
	}

	txID, err := w.Broadcaster.Register(ctx)
	if err != nil {
		return fmt.Errorf("broadcast witnesses.register: %w", err)
	}

	st.ConsecutiveHealthyTicks = 0
	st.CircuitBreakerAlerted = false
	st.RegistrationTimes = append(st.RegistrationTimes, now)
	if err := w.Store.Save(st); err != nil {
		return err
	}

	w.Logger.Info("witness re-registered successfully",
		"account", w.Cfg.Account,
		"tx_id", txID,
		"block", localStatus.LastBlockNumber,
		"daily_count", len(st.RegistrationTimes),
	)

	if err := w.Notifier.Send(
		ctx,
		fmt.Sprintf("Witness Re-Registered: %s", w.Cfg.Account),
		"Detected disabled witness that is caught up and hash-verified. Automatically re-enabled on-chain.",
		notify.ColorGreen,
		[]notify.EmbedField{
			{Name: "Account", Value: w.Cfg.Account, Inline: true},
			{Name: "Block Height", Value: fmt.Sprintf("%d (lag %d)", localStatus.LastBlockNumber, max(0, lag)), Inline: true},
			{Name: "24h Auto-Enables", Value: fmt.Sprintf("%d / %d", len(st.RegistrationTimes), w.Cfg.MaxDailyRegistrations), Inline: true},
			{Name: "Tx ID", Value: fmt.Sprintf("`%s`", txID), Inline: false},
		},
	); err != nil {
		w.Logger.Warn("failed to send Discord notification", "error", err)
	}

	return nil
}

func (w *Watchdog) handleFork(ctx context.Context, st *state.State, dryRun bool, blockNum int64, localHash, refHash, refURL string) error {
	w.Logger.Error("HASH MISMATCH DETECTED — refusing to re-register witness",
		"block", blockNum,
		"local_hash", localHash,
		"ref_hash", refHash,
		"ref", refURL,
	)
	st.ConsecutiveHealthyTicks = 0
	if !dryRun && st.LastForkAlertHash != localHash {
		st.LastForkAlertHash = localHash
		_ = w.Store.Save(st)
		_ = w.Notifier.Send(
			ctx,
			fmt.Sprintf("FORK DETECTED: %s", w.Cfg.Account),
			"Local block hash does not match reference node. Refusing to auto-register witness.",
			notify.ColorRed,
			[]notify.EmbedField{
				{Name: "Block", Value: fmt.Sprintf("%d", blockNum), Inline: true},
				{Name: "Reference", Value: refURL, Inline: true},
				{Name: "Local Hash", Value: fmt.Sprintf("`%s`", localHash), Inline: false},
				{Name: "Ref Hash", Value: fmt.Sprintf("`%s`", refHash), Inline: false},
			},
		)
	}
	return fmt.Errorf("fork detected at block %d: local=%s ref=%s", blockNum, localHash, refHash)
}

func (w *Watchdog) isPaused() bool {
	if w.Cfg.PauseFile == "" {
		return false
	}
	_, err := os.Stat(w.Cfg.PauseFile)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func (w *Watchdog) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}
