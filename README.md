# he-witness-watchdog

A lightweight Go tool (using [`github.com/srbde/hive-anther`](https://github.com/srbde/hive-anther)) triggered by a `systemd --user` timer to detect when a Hive-Engine witness has been auto-disabled, verify that the local node is caught up and hash-verified against reference RPCs, and safely re-register it on-chain with Discord event notifications.

## Features

- Zero Node.js / `nvm` / `pm2` dependency — standalone compiled Go binary.
- Queries Hive-Engine JSON-RPC directly instead of scraping log files.
- Reuses `ACCOUNT`, `ACTIVE_SIGNING_KEY`, `NODE_DOMAIN` / `NODE_IP`, and ports from your existing `hivesmartcontracts/.env` + `config.json` (no duplicated keys).
- Guardrails:
  - Pause kill switch (`touch ~/.config/he-watchdog/pause`)
  - Local `engine.service` active check
  - Lag threshold (`MAX_LAG_BLOCKS=2`)
  - Fork/hash check against reference RPC (`local.lastHash == refBlock.hash`)
  - Hysteresis (`REQUIRED_HEALTHY_TICKS=2`)
  - Cooldown (`COOLDOWN_MINUTES=30`) & 24h circuit breaker (`MAX_DAILY_REGISTRATIONS=3`)
- Event-only Discord webhook embeds (re-registered, fork detected, circuit breaker tripped).

## CLI Usage

```bash
he-watchdog --status        # Print live witness & sync snapshot
he-watchdog --dry-run       # Run decision flow without broadcasting or mutating state
he-watchdog --test-webhook  # Send a test Discord embed
```
