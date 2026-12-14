package config

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings for he-watchdog.
type Config struct {
	// Watchdog settings (from ~/.config/he-watchdog/env or process env)
	DiscordWebhookURL     string
	EngineDir             string
	ProcessManager        string
	SystemdScope          string
	PM2Bin                string
	EngineService         string
	LocalRPCURL           string
	RefRPCURLs            []string
	MaxLagBlocks          int64
	RequiredHealthyTicks  int
	Cooldown              time.Duration
	MaxDailyRegistrations int
	PauseFile             string
	StateFile             string

	// Witness settings (loaded from ENGINE_DIR/.env + ENGINE_DIR/config.json)
	Account          string
	ActiveSigningKey string
	NodeDomain       string
	NodeIP           string
	RPCPort          int
	P2PPort          int
	ChainID          string
	StreamNodes      []string
}

type engineJSONConfig struct {
	ChainID     string   `json:"chainId"`
	RPCNodePort int      `json:"rpcNodePort"`
	P2PPort     int      `json:"p2pPort"`
	Domain      string   `json:"domain"`
	StreamNodes []string `json:"streamNodes"`
}

// DefaultEnvPath returns ~/.config/he-watchdog/env.
func DefaultEnvPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "he-watchdog", "env"), nil
}

// Load reads watchdog env (if present), process environment, and ENGINE_DIR/.env + config.json.
func Load(envFilePath string) (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}

	if envFilePath == "" {
		envFilePath = filepath.Join(home, ".config", "he-watchdog", "env")
	}

	fileEnv := map[string]string{}
	if _, statErr := os.Stat(envFilePath); statErr == nil {
		parsed, parseErr := parseEnvFile(envFilePath)
		if parseErr != nil {
			return nil, fmt.Errorf("parse watchdog env %s: %w", envFilePath, parseErr)
		}
		fileEnv = parsed
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("stat watchdog env %s: %w", envFilePath, statErr)
	}

	get := func(key, fallback string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		if v := strings.TrimSpace(fileEnv[key]); v != "" {
			return v
		}
		return fallback
	}

	getInt := func(key string, fallback int) (int, error) {
		raw := get(key, "")
		if raw == "" {
			return fallback, nil
		}
		v, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return 0, fmt.Errorf("invalid integer for %s=%q: %w", key, raw, convErr)
		}
		return v, nil
	}

	maxLag, err := getInt("MAX_LAG_BLOCKS", 2)
	if err != nil {
		return nil, err
	}
	reqTicks, err := getInt("REQUIRED_HEALTHY_TICKS", 2)
	if err != nil {
		return nil, err
	}
	cooldownMins, err := getInt("COOLDOWN_MINUTES", 30)
	if err != nil {
		return nil, err
	}
	maxDaily, err := getInt("MAX_DAILY_REGISTRATIONS", 3)
	if err != nil {
		return nil, err
	}

	refRaw := get("REF_RPC_URLS", "https://he.c0ff33a.uk,https://api.hive-engine.com/rpc")
	var refURLs []string
	for part := range strings.SplitSeq(refRaw, ",") {
		trimmed := strings.TrimRight(strings.TrimSpace(part), "/")
		if trimmed != "" {
			refURLs = append(refURLs, trimmed)
		}
	}
	if len(refURLs) == 0 {
		return nil, errors.New("REF_RPC_URLS must contain at least one URL")
	}

	processManager := strings.ToLower(get("PROCESS_MANAGER", "systemd"))
	systemdScope := strings.ToLower(get("SYSTEMD_SCOPE", "user"))
	defaultService := "engine.service"
	switch processManager {
	case "pm2":
		defaultService = get("PM2_APP_NAME", "enginenode")
	case "docker":
		defaultService = get("DOCKER_CONTAINER", "hivesmartcontracts")
	case "none", "rpc":
		defaultService = "rpc"
	}
	engineService := get("ENGINE_SERVICE", defaultService)
	if processManager == "pm2" && get("PM2_APP_NAME", "") != "" {
		engineService = get("PM2_APP_NAME", defaultService)
	} else if processManager == "docker" && get("DOCKER_CONTAINER", "") != "" {
		engineService = get("DOCKER_CONTAINER", defaultService)
	}

	cfg := &Config{
		DiscordWebhookURL:     get("DISCORD_WEBHOOK_URL", ""),
		EngineDir:             get("ENGINE_DIR", filepath.Join(home, "github", "hivesmartcontracts")),
		ProcessManager:        processManager,
		SystemdScope:          systemdScope,
		PM2Bin:                get("PM2_BIN", ""),
		EngineService:         engineService,
		LocalRPCURL:           strings.TrimRight(get("LOCAL_RPC_URL", "http://127.0.0.1:5000"), "/"),
		RefRPCURLs:            refURLs,
		MaxLagBlocks:          int64(maxLag),
		RequiredHealthyTicks:  reqTicks,
		Cooldown:              time.Duration(cooldownMins) * time.Minute,
		MaxDailyRegistrations: maxDaily,
		PauseFile:             get("PAUSE_FILE", filepath.Join(home, ".config", "he-watchdog", "pause")),
		StateFile:             get("STATE_FILE", filepath.Join(home, ".local", "state", "he-watchdog", "state.json")),
	}

	if err := cfg.loadEngineConfig(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (c *Config) loadEngineConfig() error {
	engineEnvPath := filepath.Join(c.EngineDir, ".env")
	engineEnv, err := parseEnvFile(engineEnvPath)
	if err != nil {
		return fmt.Errorf("read engine .env %s: %w", engineEnvPath, err)
	}

	configJSONPath := filepath.Join(c.EngineDir, "config.json")
	rawJSON, err := os.ReadFile(configJSONPath)
	if err != nil {
		return fmt.Errorf("read engine config.json %s: %w", configJSONPath, err)
	}

	var ec engineJSONConfig
	if err := json.Unmarshal(rawJSON, &ec); err != nil {
		return fmt.Errorf("parse engine config.json %s: %w", configJSONPath, err)
	}

	c.Account = strings.TrimSpace(engineEnv["ACCOUNT"])
	c.ActiveSigningKey = strings.TrimSpace(engineEnv["ACTIVE_SIGNING_KEY"])
	c.NodeDomain = strings.TrimSpace(engineEnv["NODE_DOMAIN"])
	c.NodeIP = strings.TrimSpace(engineEnv["NODE_IP"])
	if c.NodeDomain == "" && c.NodeIP == "" {
		c.NodeDomain = strings.TrimSpace(ec.Domain)
	}

	c.RPCPort = ec.RPCNodePort
	if extRPC := strings.TrimSpace(engineEnv["RPCNODEPORT"]); extRPC != "" {
		if p, convErr := strconv.Atoi(extRPC); convErr == nil && p > 0 {
			c.RPCPort = p
		}
	}
	c.P2PPort = ec.P2PPort
	if extP2P := strings.TrimSpace(engineEnv["P2PPORT"]); extP2P != "" {
		if p, convErr := strconv.Atoi(extP2P); convErr == nil && p > 0 {
			c.P2PPort = p
		}
	}

	c.ChainID = ec.ChainID
	if c.ChainID == "" {
		c.ChainID = "mainnet-hive"
	}
	c.StreamNodes = ec.StreamNodes
	if len(c.StreamNodes) == 0 {
		c.StreamNodes = []string{"https://api.hive.blog", "https://api.deathwing.me"}
	}

	if c.Account == "" {
		return fmt.Errorf("ACCOUNT missing in %s", engineEnvPath)
	}
	if c.ActiveSigningKey == "" {
		return fmt.Errorf("ACTIVE_SIGNING_KEY missing in %s", engineEnvPath)
	}
	if c.NodeDomain == "" && c.NodeIP == "" {
		return fmt.Errorf("neither NODE_DOMAIN nor NODE_IP found in %s or %s", engineEnvPath, configJSONPath)
	}
	if c.NodeDomain != "" && c.NodeIP != "" {
		return fmt.Errorf("both NODE_DOMAIN and NODE_IP specified in %s; only one is allowed", engineEnvPath)
	}
	if c.RPCPort <= 0 || c.P2PPort <= 0 {
		return fmt.Errorf("invalid RPC/P2P ports (%d/%d) in %s", c.RPCPort, c.P2PPort, configJSONPath)
	}

	return nil
}

func parseEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if after, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(after)
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		values[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}
