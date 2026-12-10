package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromFiles(t *testing.T) {
	tmp := t.TempDir()
	engineDir := filepath.Join(tmp, "engine")
	if err := os.MkdirAll(engineDir, 0o755); err != nil {
		t.Fatal(err)
	}

	engineEnv := "ACCOUNT=locolombia\nACTIVE_SIGNING_KEY=5KTestKey\nNODE_DOMAIN=engine.thecrazygm.com\n"
	if err := os.WriteFile(filepath.Join(engineDir, ".env"), []byte(engineEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	engineJSON := `{"chainId":"mainnet-hive","rpcNodePort":5000,"p2pPort":5001,"streamNodes":["https://api.hive.blog"]}`
	if err := os.WriteFile(filepath.Join(engineDir, "config.json"), []byte(engineJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	watchdogEnv := "ENGINE_DIR=" + engineDir + "\nMAX_LAG_BLOCKS=3\nREQUIRED_HEALTHY_TICKS=4\n"
	watchdogEnvPath := filepath.Join(tmp, "env")
	if err := os.WriteFile(watchdogEnvPath, []byte(watchdogEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(watchdogEnvPath)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Account != "locolombia" {
		t.Fatalf("Account = %q, want locolombia", cfg.Account)
	}
	if cfg.NodeDomain != "engine.thecrazygm.com" {
		t.Fatalf("NodeDomain = %q, want engine.thecrazygm.com", cfg.NodeDomain)
	}
	if cfg.MaxLagBlocks != 3 || cfg.RequiredHealthyTicks != 4 {
		t.Fatalf("got lag=%d ticks=%d, want 3 and 4", cfg.MaxLagBlocks, cfg.RequiredHealthyTicks)
	}
	if cfg.RPCPort != 5000 || cfg.P2PPort != 5001 {
		t.Fatalf("got ports %d/%d, want 5000/5001", cfg.RPCPort, cfg.P2PPort)
	}
}
