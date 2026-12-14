package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	ManagerSystemd = "systemd"
	ManagerPM2     = "pm2"
	ManagerDocker  = "docker"
	ManagerNone    = "none"
	ManagerRPC     = "rpc"
)

// Checker reports whether the local Hive-Engine node process is running.
type Checker interface {
	IsActive(ctx context.Context, service string) (bool, error)
	Describe(service string) string
}

// NewChecker returns a Checker for the configured process manager.
func NewChecker(manager, systemdScope, pm2Bin string) (Checker, error) {
	switch strings.ToLower(strings.TrimSpace(manager)) {
	case "", ManagerSystemd:
		scope := strings.ToLower(strings.TrimSpace(systemdScope))
		if scope == "" {
			scope = "user"
		}
		if scope != "user" && scope != "system" {
			return nil, fmt.Errorf("invalid SYSTEMD_SCOPE %q (expected user or system)", systemdScope)
		}
		return &systemdChecker{scope: scope}, nil
	case ManagerPM2:
		return &pm2Checker{bin: strings.TrimSpace(pm2Bin)}, nil
	case ManagerDocker:
		return &dockerChecker{}, nil
	case ManagerNone, ManagerRPC:
		return &noopChecker{}, nil
	default:
		return nil, fmt.Errorf("invalid PROCESS_MANAGER %q (expected systemd, pm2, docker, none, or rpc)", manager)
	}
}

type systemdChecker struct {
	scope string
}

func (s *systemdChecker) Describe(service string) string {
	return fmt.Sprintf("%s via systemd/%s", service, s.scope)
}

func (s *systemdChecker) IsActive(ctx context.Context, service string) (bool, error) {
	args := []string{"is-active", "--quiet", service}
	if s.scope == "user" {
		args = append([]string{"--user"}, args...)
	}
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return false, nil
	}
	return false, err
}

type pm2Checker struct {
	bin string
}

func (p *pm2Checker) Describe(service string) string {
	return fmt.Sprintf("%s via pm2", service)
}

func (p *pm2Checker) IsActive(ctx context.Context, appName string) (bool, error) {
	pm2Path, err := resolvePM2Binary(p.bin)
	if err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, pm2Path, "jlist")
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("run %s jlist: %w", pm2Path, err)
	}
	return ParsePM2JList(out, appName)
}

type pm2Process struct {
	Name   string `json:"name"`
	PM2Env struct {
		Status string `json:"status"`
	} `json:"pm2_env"`
}

// ParsePM2JList parses `pm2 jlist` JSON output and returns true if appName is online.
func ParsePM2JList(raw []byte, appName string) (bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return false, nil
	}

	var procs []pm2Process
	if err := json.Unmarshal([]byte(trimmed), &procs); err != nil {
		// PM2 occasionally prints "[PM2] ..." banner lines before the JSON array.
		parsed := false
		for i := 0; i < len(trimmed); i++ {
			if trimmed[i] == '[' && (i == 0 || trimmed[i-1] == '\n') {
				if unmarshalErr := json.Unmarshal([]byte(trimmed[i:]), &procs); unmarshalErr == nil {
					parsed = true
					break
				}
			}
		}
		if !parsed {
			return false, fmt.Errorf("parse pm2 jlist output: %w", err)
		}
	}

	for _, proc := range procs {
		if proc.Name == appName && strings.EqualFold(proc.PM2Env.Status, "online") {
			return true, nil
		}
	}
	return false, nil
}

func resolvePM2Binary(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("PM2_BIN %s not accessible: %w", explicit, err)
		}
		return explicit, nil
	}
	if found, err := exec.LookPath("pm2"); err == nil {
		return found, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "pm2"))
		if len(matches) > 0 {
			sort.Strings(matches)
			return matches[len(matches)-1], nil
		}
	}
	for _, candidate := range []string{"/usr/local/bin/pm2", "/usr/bin/pm2"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("pm2 binary not found in PATH or ~/.nvm; set PM2_BIN or use PROCESS_MANAGER=none")
}

type dockerChecker struct{}

func (d *dockerChecker) Describe(service string) string {
	return fmt.Sprintf("%s via docker", service)
}

func (d *dockerChecker) IsActive(ctx context.Context, container string) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", container)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, nil
		}
		return false, fmt.Errorf("docker inspect %s: %w", container, err)
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

type noopChecker struct{}

func (n *noopChecker) Describe(_ string) string {
	return "rpc-only (PROCESS_MANAGER=none)"
}

func (n *noopChecker) IsActive(_ context.Context, _ string) (bool, error) {
	return true, nil
}
