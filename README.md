# he-witness-watchdog

A lightweight, standalone Go watchdog for Hive-Engine witness nodes that detects when your witness has been auto-disabled on-chain, verifies that your local node is caught up and hash-consistent against reference RPCs, and safely broadcasts `witnesses.register` (`enabled: true`) using [`github.com/srbde/hive-anther`](https://github.com/srbde/hive-anther).

Works with **systemd** (user or system), **PM2**, **Docker**, or **RPC-only** setups—either as a one-shot timer/cron command or a built-in `--daemon` loop with **zero Node.js, `nvm`, or log-scraping dependencies**.

---

## Why This Exists

Hive-Engine automatically disables a witness after consecutive missed rounds (`maxRoundsMissedInARow`). When a witness falls briefly behind (kernel reboot, ISP blip, upstream Hive RPC hiccup), it catches back up on its own—but stays disabled until an operator manually runs `witness_action.js register`.

Instead of polling log files with bash or running a long-lived Node daemon, `he-witness-watchdog`:

- Checks `engine.service` directly via `systemctl --user`.
- Queries the on-chain `witnesses.witnesses` table and `blockchain.getStatus` / `blockchain.getBlockInfo` directly over HTTP JSON-RPC.
- Reuses `ACCOUNT`, `ACTIVE_SIGNING_KEY`, `NODE_DOMAIN` / `NODE_IP`, ports, `chainId`, and `streamNodes` from your existing `hivesmartcontracts/.env` and `config.json` (no duplicated keys).
- Broadcasts locally signed `custom_json` transactions directly to Hive via `hive-anther` and sends color-coded Discord webhook alerts on events.

---

## Decision Flow

```mermaid
flowchart TD
    T["systemd timer (every 2m)"] --> P{"Pause file exists?"}
    P -- Yes --> X0["Log paused & exit 0"]
    P -- No --> S{"engine.service active?"}
    S -- No --> R0["Reset healthy streak & exit 0"]
    S -- Yes --> W{"On-chain enabled == true?"}
    W -- Yes --> R0
    W -- No --> L{"Local lag <= MAX_LAG_BLOCKS?"}
    L -- No --> R1["Reset streak & exit 0"]
    L -- Yes --> F{"local.lastHash == refBlock.hash?"}
    F -- No --> FA["Refuse register + Discord FORK alert"]
    F -- Yes --> H{"Healthy streak >= REQUIRED_HEALTHY_TICKS?"}
    H -- No --> H1["Increment streak in state.json & exit 0"]
    H -- Yes --> CB{"Cooldown & 24h cap OK?"}
    CB -- No --> CBA["Refuse register + Discord CIRCUIT-BREAKER alert"]
    CB -- Yes --> B["Broadcast witnesses.register (enabled: true)"]
    B --> N["Update state.json + Discord RE-REGISTERED alert"]
```

---

## Safety Guardrails

- **Auto-re-enable only:** Never proactively unregisters your witness, avoiding false-positive disables from transient RPC blips.
- **Fork / hash verification:** Compares your local `lastHash` against the reference node's `getBlockInfo(height).hash` before registering. A mismatch aborts registration and sends a deduplicated red Discord alert.
- **Hysteresis (`REQUIRED_HEALTHY_TICKS`):** Requires consecutive healthy ticks (default `2`, ~4 minutes) before broadcasting so a flapping node doesn't bounce on and off.
- **Cooldown & 24h circuit breaker:** Enforces a minimum cooldown between broadcasts (default `30m`) and a rolling 24-hour cap (default `3`). If hit, it stops auto-enabling and sends an amber Discord alert for manual investigation.
- **Maintenance kill switch:** Create the pause file (`touch ~/.config/he-watchdog/pause`) to suspend auto-registration during planned maintenance.

---

## Installation

### 1. Build & Install the Binary

Requires Go 1.24+ (tested with Go 1.27):

```bash
git clone https://github.com/TheCrazyGM/he-witness-watchdog.git
cd he-witness-watchdog
mkdir -p ~/.local/bin
go build -o ~/.local/bin/he-watchdog ./cmd/he-watchdog
```

### 2. Configure `~/.config/he-watchdog/env`

```bash
mkdir -p ~/.config/he-watchdog
cat > ~/.config/he-watchdog/env <<'EOF'
# Optional: Discord channel webhook URL for event alerts (leave empty to disable)
DISCORD_WEBHOOK_URL=https://discord.com/api/webhooks/...

# Path to your live hivesmartcontracts checkout (reads .env and config.json from here)
ENGINE_DIR=/home/you/github/hivesmartcontracts
ENGINE_SERVICE=engine.service

# Local and reference Hive-Engine RPC base URLs (comma-separated for failover)
LOCAL_RPC_URL=http://127.0.0.1:5000
REF_RPC_URLS=https://he.c0ff33a.uk,https://api.hive-engine.com/rpc

# Guardrail thresholds
MAX_LAG_BLOCKS=8
REQUIRED_HEALTHY_TICKS=2
COOLDOWN_MINUTES=30
MAX_DAILY_REGISTRATIONS=3

# Optional overrides
PAUSE_FILE=/home/you/.config/he-watchdog/pause
STATE_FILE=/home/you/.local/state/he-watchdog/state.json
EOF
chmod 600 ~/.config/he-watchdog/env
```

> **Tip on `MAX_LAG_BLOCKS`:** If your node uses a larger `streamerConfig.antiForkBufferMaxSize` (e.g., `5`) than the reference RPC (default `2`), a fully synced node will normally sit 3–4 sidechain blocks behind the reference node. Setting `MAX_LAG_BLOCKS=8` accommodates that offset while still staying well inside a single witness round.

### 3. Verify Before Enabling the Timer

```bash
# Check live witness status, sync lag, and hash match
he-watchdog --status

# Run the full decision path without broadcasting or modifying state
he-watchdog --dry-run

# Verify Discord webhook delivery (optional)
he-watchdog --test-webhook
```

### 4. Run It: `systemd` Timer **or** PM2 Daemon

#### Option A — `systemd --user` Timer

```bash
mkdir -p ~/.config/systemd/user
cp systemd/he-watchdog.service systemd/he-watchdog.timer ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now he-watchdog.timer
```

Check timer and logs:

```bash
systemctl --user status he-watchdog.timer
journalctl --user -u he-watchdog -n 30 --no-pager
```

#### Option B — PM2 Quick Start (Most Witness Operators)

Set `PROCESS_MANAGER=none` (recommended — relies directly on local RPC `getStatus` + lag + hash match with zero `pm2`/`nvm` PATH friction) or `PROCESS_MANAGER=pm2` with `PM2_APP_NAME=enginenode` in `~/.config/he-watchdog/env`, then launch the built-in `--daemon` loop inside PM2:

```bash
pm2 start ~/.local/bin/he-watchdog --name he-watchdog -- --daemon --interval 2m
pm2 save
pm2 logs he-watchdog
```

*(You can also run one-shot via `crontab`: `*/2 * * * * ~/.local/bin/he-watchdog >> ~/.local/share/he-watchdog/cron.log 2>&1`.)*

---

## Configuration Reference

All settings can be set in `~/.config/he-watchdog/env` or overridden via environment variables:

| Variable                  | Default                                                 | Description                                                                                                      |
| ------------------------- | ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `DISCORD_WEBHOOK_URL`     | _(empty)_                                               | Discord channel webhook URL for event embeds (disabled detected, re-registered, fork detected, circuit breaker). |
| `ENGINE_DIR`              | `~/github/hivesmartcontracts`                           | Path containing your node's `.env` (`ACCOUNT`, `ACTIVE_SIGNING_KEY`, `NODE_DOMAIN`/`NODE_IP`) and `config.json`. |
| `PROCESS_MANAGER`         | `systemd`                                               | How to check if the local node is running: `systemd`, `pm2`, `docker`, or `none`/`rpc` (RPC-only check).         |
| `SYSTEMD_SCOPE`           | `user`                                                  | When `PROCESS_MANAGER=systemd`: `user` (`systemctl --user`) or `system` (`systemctl`).                           |
| `ENGINE_SERVICE`          | `engine.service`                                        | Service/app/container name checked by `PROCESS_MANAGER` (defaults to `enginenode` for `pm2`).                    |
| `PM2_APP_NAME`            | `enginenode`                                            | Alias for `ENGINE_SERVICE` when `PROCESS_MANAGER=pm2`.                                                           |
| `PM2_BIN`                 | _(auto)_                                                | Optional explicit path to `pm2` when `PROCESS_MANAGER=pm2` (auto-searches `$PATH` and `~/.nvm`).                 |
| `DOCKER_CONTAINER`        | `hivesmartcontracts`                                    | Alias for `ENGINE_SERVICE` when `PROCESS_MANAGER=docker`.                                                        |
| `LOCAL_RPC_URL`           | `http://127.0.0.1:5000`                                 | Local Hive-Engine JSON-RPC base URL.                                                                             |
| `REF_RPC_URLS`            | `https://he.c0ff33a.uk,https://api.hive-engine.com/rpc` | Comma-separated reference Hive-Engine RPC URLs tried in order.                                                   |
| `MAX_LAG_BLOCKS`          | `2`                                                     | Maximum sidechain block lag vs. reference node to consider the node caught up.                                   |
| `REQUIRED_HEALTHY_TICKS`  | `2`                                                     | Consecutive healthy timer ticks required before re-registering.                                                  |
| `COOLDOWN_MINUTES`        | `30`                                                    | Minimum minutes between automatic re-registrations.                                                              |
| `MAX_DAILY_REGISTRATIONS` | `3`                                                     | Maximum automatic re-registrations in a rolling 24-hour window.                                                  |
| `PAUSE_FILE`              | `~/.config/he-watchdog/pause`                           | If this file exists, the watchdog skips all checks and exits cleanly.                                            |
| `STATE_FILE`              | `~/.local/state/he-watchdog/state.json`                 | Persistent JSON state file for streak, cooldown, daily cap, and alert deduplication.                             |

---

## Day-to-Day Operations

```bash
# Pause auto-re-registration during planned maintenance
touch ~/.config/he-watchdog/pause

# Resume auto-re-registration
rm ~/.config/he-watchdog/pause

# Inspect current health snapshot
he-watchdog --status

# Run unit tests
go test -v ./...
```

---

## License

MIT
