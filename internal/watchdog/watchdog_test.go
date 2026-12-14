package watchdog

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TheCrazyGM/he-witness-watchdog/internal/config"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/notify"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/rpc"
	"github.com/TheCrazyGM/he-witness-watchdog/internal/state"
)

type fakeService struct {
	active bool
}

func (f *fakeService) IsActive(_ context.Context, _ string) (bool, error) {
	return f.active, nil
}

type fakeRPC struct {
	refStatus   *rpc.Status
	localStatus *rpc.Status
	refBlock    *rpc.BlockInfo
	witness     *rpc.WitnessRecord
}

func (f *fakeRPC) GetStatus(_ context.Context, _ string) (*rpc.Status, error) {
	return f.localStatus, nil
}
func (f *fakeRPC) GetBlockInfo(_ context.Context, _ string, _ int64) (*rpc.BlockInfo, error) {
	return f.refBlock, nil
}
func (f *fakeRPC) GetWitness(_ context.Context, _, _ string) (*rpc.WitnessRecord, error) {
	return f.witness, nil
}
func (f *fakeRPC) FirstHealthyRef(_ context.Context, _ []string) (string, *rpc.Status, error) {
	return "https://ref.example", f.refStatus, nil
}

type fakeBroadcaster struct {
	calls int
}

func (f *fakeBroadcaster) Register(_ context.Context) (string, error) {
	f.calls++
	return "deadbeef1234", nil
}

type fakeNotifier struct {
	titles []string
	colors []int
}

func (f *fakeNotifier) Send(_ context.Context, title, _ string, color int, _ []notify.EmbedField) error {
	f.titles = append(f.titles, title)
	f.colors = append(f.colors, color)
	return nil
}

type memStore struct {
	st *state.State
}

func (m *memStore) Load() (*state.State, error) {
	if m.st == nil {
		m.st = &state.State{}
	}
	cp := *m.st
	cp.RegistrationTimes = append([]time.Time(nil), m.st.RegistrationTimes...)
	return &cp, nil
}
func (m *memStore) Save(st *state.State) error {
	cp := *st
	cp.RegistrationTimes = append([]time.Time(nil), st.RegistrationTimes...)
	m.st = &cp
	return nil
}

func newTestWatchdog(t *testing.T) (*Watchdog, *fakeService, *fakeRPC, *fakeBroadcaster, *fakeNotifier, *memStore) {
	t.Helper()
	svc := &fakeService{active: true}
	r := &fakeRPC{
		refStatus:   &rpc.Status{LastBlockNumber: 1000, LastHash: "aaa"},
		localStatus: &rpc.Status{LastBlockNumber: 1000, LastHash: "aaa"},
		refBlock:    &rpc.BlockInfo{BlockNumber: 1000, Hash: "aaa"},
		witness:     &rpc.WitnessRecord{Account: "locolombia", Enabled: false},
	}
	b := &fakeBroadcaster{}
	n := &fakeNotifier{}
	s := &memStore{}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	w := &Watchdog{
		Cfg: &config.Config{
			Account:               "locolombia",
			EngineService:         "engine.service",
			LocalRPCURL:           "http://127.0.0.1:5000",
			RefRPCURLs:            []string{"https://ref.example"},
			MaxLagBlocks:          2,
			RequiredHealthyTicks:  2,
			Cooldown:              30 * time.Minute,
			MaxDailyRegistrations: 3,
			PauseFile:             filepath.Join(t.TempDir(), "pause"),
		},
		Service:     svc,
		RPC:         r,
		Broadcaster: b,
		Notifier:    n,
		Store:       s,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:         func() time.Time { return now },
	}
	return w, svc, r, b, n, s
}

func TestWatchdogSkipsWhenEnabled(t *testing.T) {
	w, _, r, b, n, _ := newTestWatchdog(t)
	r.witness.Enabled = true

	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if b.calls != 0 || len(n.titles) != 0 {
		t.Fatalf("expected no broadcast/alerts, got calls=%d alerts=%v", b.calls, n.titles)
	}
}

func TestWatchdogHysteresisThenRegisters(t *testing.T) {
	w, _, _, b, n, s := newTestWatchdog(t)

	// Tick 1: builds streak to 1, sends one-shot red disabled alert, does not broadcast yet.
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("tick 1 err: %v", err)
	}
	if b.calls != 0 || s.st.ConsecutiveHealthyTicks != 1 || !s.st.DisabledAlerted {
		t.Fatalf("after tick 1: calls=%d streak=%d disabledAlerted=%v", b.calls, s.st.ConsecutiveHealthyTicks, s.st.DisabledAlerted)
	}
	if len(n.titles) != 1 || !strings.Contains(n.titles[0], "Disabled") || n.colors[0] != notify.ColorRed {
		t.Fatalf("after tick 1 unexpected alerts: titles=%v colors=%v", n.titles, n.colors)
	}

	// Tick 2: streak hits 2 -> broadcasts and sends green re-registered alert.
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("tick 2 err: %v", err)
	}
	if b.calls != 1 {
		t.Fatalf("after tick 2: calls=%d, want 1", b.calls)
	}
	if len(n.titles) != 2 || !strings.Contains(n.titles[1], "Re-Registered") || n.colors[1] != notify.ColorGreen {
		t.Fatalf("unexpected alerts: titles=%v colors=%v", n.titles, n.colors)
	}
	if s.st.ConsecutiveHealthyTicks != 0 || len(s.st.RegistrationTimes) != 1 {
		t.Fatalf("state after register: %+v", s.st)
	}
}

func TestWatchdogAlertsOnceWhenDisabledAndResetsWhenEnabled(t *testing.T) {
	w, _, r, b, n, s := newTestWatchdog(t)
	r.localStatus.LastBlockNumber = 900 // lagging by 100 blocks

	// Tick 1: disabled & lagging -> sends red alert once.
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("tick 1 err: %v", err)
	}
	// Tick 2: still disabled & lagging -> must NOT spam another alert.
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("tick 2 err: %v", err)
	}
	if b.calls != 0 || len(n.titles) != 1 || !strings.Contains(n.titles[0], "Disabled") || n.colors[0] != notify.ColorRed {
		t.Fatalf("expected 1 red disabled alert, got calls=%d titles=%v colors=%v", b.calls, n.titles, n.colors)
	}

	// Witness becomes enabled -> clears DisabledAlerted.
	r.witness.Enabled = true
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("enabled tick err: %v", err)
	}
	if s.st.DisabledAlerted {
		t.Fatal("expected DisabledAlerted to reset when witness is enabled")
	}

	// Witness drops again -> fires a fresh red alert.
	r.witness.Enabled = false
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("second outage tick err: %v", err)
	}
	if len(n.titles) != 2 || !strings.Contains(n.titles[1], "Disabled") {
		t.Fatalf("expected second disabled alert after recovery, got %v", n.titles)
	}
}

func TestWatchdogRefusesForkAndDeduplicatesAlert(t *testing.T) {
	w, _, r, b, n, s := newTestWatchdog(t)
	s.st = &state.State{DisabledAlerted: true}
	r.localStatus.LastHash = "bad-fork-hash"

	if err := w.Run(context.Background(), false); err == nil {
		t.Fatal("expected fork error, got nil")
	}
	if err := w.Run(context.Background(), false); err == nil {
		t.Fatal("expected fork error on second tick, got nil")
	}
	if b.calls != 0 {
		t.Fatalf("must not register on fork, calls=%d", b.calls)
	}
	if len(n.titles) != 1 || !strings.Contains(n.titles[0], "FORK") {
		t.Fatalf("expected 1 deduplicated fork alert, got %v", n.titles)
	}
}

func TestWatchdogRespectsCooldownAndDailyCap(t *testing.T) {
	w, _, _, b, n, s := newTestWatchdog(t)
	now := w.Now()
	s.st = &state.State{
		ConsecutiveHealthyTicks: 1,
		DisabledAlerted:         true,
		RegistrationTimes:       []time.Time{now.Add(-10 * time.Minute)},
	}

	// Blocked by 30m cooldown.
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if b.calls != 0 {
		t.Fatalf("expected cooldown block, got calls=%d", b.calls)
	}

	// Blocked by 24h cap (3 registrations > 30m ago).
	s.st = &state.State{
		ConsecutiveHealthyTicks: 1,
		DisabledAlerted:         true,
		RegistrationTimes: []time.Time{
			now.Add(-5 * time.Hour),
			now.Add(-3 * time.Hour),
			now.Add(-1 * time.Hour),
		},
	}
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if b.calls != 0 {
		t.Fatalf("expected daily cap block, got calls=%d", b.calls)
	}
	if len(n.titles) != 1 || !strings.Contains(n.titles[0], "Circuit Breaker") {
		t.Fatalf("expected circuit breaker alert, got %v", n.titles)
	}
}

func TestWatchdogPauseFileSkips(t *testing.T) {
	w, _, _, b, _, _ := newTestWatchdog(t)
	if err := os.WriteFile(w.Cfg.PauseFile, []byte("maintenance\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Run(context.Background(), false); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if b.calls != 0 {
		t.Fatalf("expected paused skip, got calls=%d", b.calls)
	}
}

func TestWatchdogDryRunDoesNotBroadcast(t *testing.T) {
	w, _, _, b, n, s := newTestWatchdog(t)
	s.st = &state.State{ConsecutiveHealthyTicks: 1}

	if err := w.Run(context.Background(), true); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if b.calls != 0 || len(n.titles) != 0 {
		t.Fatalf("dry-run must not broadcast or notify, calls=%d alerts=%v", b.calls, n.titles)
	}
}
