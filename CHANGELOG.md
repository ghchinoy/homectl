# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and [Common Changelog](https://common-changelog.org/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **Native Lutron Light Groups & Priority Tagging (`control-wwu`):** Added `lutron_groups` and `lutron_priority_zones` in `config.json`, `GET /api/lutron/groups` and `POST /api/lutron/group` REST endpoints (guarded by `requireLocalOrigin`), `Priority` enrichment on `GET /api/lutron/devices`, CLI `homectl lutron list groups` and `homectl lutron set group` (`--dry-run`, `--json`), Lustrous group/priority cards in Web UI, and group/priority rows in the Bubble Tea TUI.

### Changed
- **Go Toolchain & Module Security:** Bumped workspace Go floor to `1.26.12` (`1.27.5` in `evals/mcp`), upgraded `golang.org/x/net@v0.64.0`, `golang.org/x/crypto@v0.60.0`, `github.com/pion/dtls/v3@v3.1.14`, `github.com/modelcontextprotocol/go-sdk@v1.9.1`, and `github.com/mark3labs/mcp-go@v1.10.0` to clear all `govulncheck` advisories.
- **GitHub Actions Node 24 Pinning:** Upgraded all pinned workflow action SHAs across `ci.yml`, `docs.yml`, and `release.yml` (`checkout@v7.0.1`, `setup-go@v7.1.0`, `setup-node@v7.2.0`, `configure-pages@v6.0.0`, `upload-pages-artifact@v5.0.1`, `deploy-pages@v5.0.1`, `attest-build-provenance@v4.2.2`).
- **Web UI & Starlight Docs Dependencies:** Upgraded `@ghchinoy/lustrous-lit` from `0.2.0` to `0.6.0` in `ui/`, and upgraded `astro@7.5.3` / `@astrojs/starlight@0.43.4` with `css-select` / `css-what` security overrides in `docs/` (`0` npm audit advisories).

### Fixed
- **Camera RTSP-to-MJPEG Stream Proxy (`control-v0k`):** Aligned `/api/security/stream` multipart boundary (`boundary=ffmpeg` with explicit `ffmpeg -boundary_tag ffmpeg`), added `Cache-Control: no-cache`, `Pragma: no-cache`, and `X-Accel-Buffering: no` headers with per-chunk `http.Flusher` flushing, deferred `200 OK` until the first frame arrives (returning credential-redacted `502 Bad Gateway` on immediate FFmpeg/RTSP errors), and added SSRF-checked per-camera `camera_streams` path/URL overrides in `config.json`.
- **API & Frontend Hardening:** Disabled HTTP redirects on `/api/sonos/art` proxy requests to block redirect-based SSRF, added upfront `id`/`action` validation on `/api/roborock/control`, added `ResponseHeaderTimeout` on `/api/roborock/events` SSE proxying, serialized empty REST API slices as `[]`, added `AbortController` + monotonic sequence guards to Sonos source loading in `ui/src/dashboard.ts`, and hardened `ui/src/api.ts` `fetch` parsing (`204`/invalid-JSON handling and `AbortSignal` support).
- **Go Test Readability:** Standardized test failure messages across `cmd/mcp-sonos`, `modules/roborock`, `pkg/config`, `ui`, `tests/mcpe2e`, and `evals/mcp` to include function names and inputs.

## [0.5.0] - 2026-12-15

_Native Go Roborock vertical (local server + direct LAN mode + MCP/skill/plugin), Lustrous Lit Web UI migration, Sonos & Roborock MCP schema hardening, and two-layer MCP stdio E2E + Genkit Go SDK eval suites._

### Added
- **Roborock Native Go Vertical (`modules/roborock`, `cmd/mcp-roborock`):** Full native Go port of `local_roborock_server` with embedded Mochi MQTT broker, Pion WebRTC TURN relay, Cloud v4 login, direct LAN (`:58866`/`:58867`) keep-official-app control, CLI subcommands, `mcp-roborock` stdio server, `roborock-fleet` skill, and Agent Plugin bundle ([control-mra]).
- **Lustrous Lit Web UI (`@ghchinoy/lustrous-lit`):** Migrated Web UI dashboard to Lustrous components with boot loading spinner, sticky section jump navigation, and collapsible off-LAN Roborock card.
- **Two-Layer MCP Test & Genkit Eval Suites:** Added Layer 1 deterministic stdio subprocess E2E and SEP-2106 contract/budget tests in `tests/mcpe2e/` (running in `make test` and CI) plus Layer 2 isolated Genkit Go SDK (`v1.15.0`) MCPHost and live Gemini skill-guardrail evals in `evals/mcp/` (`make test-mcp-genkit`, `make eval-mcp`) ([control-9c8]).
- **MCP Schema Enums & Annotations:** Added explicit JSON Schema `enum` lists on `sonos_control.action`, `sonos_queue_edit.{action,repeat_mode}`, and `roborock_control.action`, plus `mcp.ToolAnnotations` across all 6 `mcp-roborock` tools ([control-wqo], [control-9c8]).
- **Marketplace & Release Packaging:** Registered `plugins/roborock` in `.claude-plugin/marketplace.json`, included `./modules/roborock/...` in release verification gates, and added `homectl-mcp-roborock` to cross-compiled release archives.

### Changed
- **Sonos Acoustic Guardrail & Hermetic Test Isolation:** Strengthened `>60%`/`>80%` volume guardrails in `skills/sonos-soundscape/SKILL.md` and `sonos_set_volume` tool metadata, added `HOMECTL_SONOS_DISABLE_DISCOVERY=1` for hermetic tests/evals, and preserved non-1400 ports in Sonos topology location helpers.
- **Architecture Diagrams:** Updated `scripts/build-diagrams.sh` to mirror both `sonos` and `roborock` architecture diagrams into plugin bundles and committed freshly built `.webp` assets.
- **Security & CI Dependencies:** Resolved `@ghchinoy/lustrous-lit` lockfile resolution in CI and upgraded Go modules (including `github.com/pion/dtls/v3@v3.1.4`) to clear `govulncheck` findings.

### Fixed
- **Sonos MCP Empty Slices & DHCP IP Drift:** Serialized empty slices as `[]` instead of `null` across `sonos_list_speakers`, `sonos_get_topology`, `sonos_get_queue`, `sonos_list_favorites`, and `sonos_list_services`, and refreshed stale cached IPs in `sonos_cache.json` whenever topology resolves live member IPs ([control-59l]).
- **Roborock MCP Output Schema Validation:** Switched `StatusResult`, `RoomsResult`, and `ControlResult` dynamic payload fields from `json.RawMessage` (`[]byte`) to `any` so `mcp-go-sdk` SEP-2106 output validation accepts JSON objects and arrays ([control-9c8]).
- **Roborock Direct LAN Frames:** Appended CRC32 on payloadless HELLO frames and reused `LANFleet` cache in `homectl serve`.

---

## [0.4.0] - 2026-11-14

_Security hardening, agent-aware CLI & MCP parity, legacy Sonos cache self-healing, Agent Plugins v1.0.0 conformance, embedded Web UI, and SLSA-attested binary release automation._

### Added
- **Agent-Aware CLI Parity:** Added command grouping (`GroupID`), `Long`/`Example` help blocks across all 38 commands, `-o / --output`, `--limit`, `NO_COLOR`, and `HOMECTL_NO_TUI` headless guards, `--json` and `--dry-run` support on `sonos play/pause/stop/next/prev`, and `HOMECTL_QOLSYS_HOST` / `HOMECTL_QOLSYS_TOKEN` environment variable and `config.json` fallbacks ([control-rr6]).
- **MCP Tool Annotations & Queue Dry-Run:** Added `mcp.ToolAnnotations` (`ReadOnlyHint`, `DestructiveHint`, `IdempotentHint`) across all 12 tools in `cmd/mcp-sonos`, `dry_run` preview mode on `sonos_queue_edit`, and `.claude-plugin/marketplace.json` discovery index ([control-rr6], [control-qln]).
- **Embedded Web UI & Tag-Aligned Release Pipeline:** Added automatic `go:embed` Web UI fallback in `homectl serve`, dynamic git-tag `VERSION` derivation in `Makefile`, and SHA-pinned `.github/workflows/ci.yml` and `.github/workflows/release.yml` workflows building `{darwin,linux}/{amd64,arm64}` binaries with SHA-256 checksums and SLSA provenance ([control-2bi], [control-3lv]).
- **GM3 Starlight Documentation Theme:** Replaced Catppuccin theme with GM3 design tokens and self-hosted Google Sans Flex / Google Sans Code fonts.
- **Expanded Mock & Protocol Test Suites:** Added `cmd/serve_test.go`, `pkg/qolsys/client_test.go`, `cmd/sync-skills/main_test.go`, `modules/sonos/events_test.go`, and in-memory mTLS LEAP mock server tests in `pkg/leap/client_test.go` ([control-9ch]).

### Changed
- **Toolchain & Dependency Upgrades:** Raised Go workspace floor to `1.26.11` across root, `modules/core`, and `modules/sonos`; migrated `pkg/qolsys` from archived `nhooyr.io/websocket` to `github.com/coder/websocket`; replaced `axios` in `ui/src/api.ts` with native browser `fetch`; and enforced `engines.node >= 22.23.4` ([control-i16], [control-601]).
- **Concurrent Sonos Status Endpoint:** Updated `/api/sonos/status` to poll speakers concurrently, skip non-rendering bridges (`status: "BRIDGE"`), and resolve `x-rincon:` stereo-pair/group followers to their authoritative coordinator ([control-2bi]).
- **Installer Hardening:** Updated `scripts/install.sh` to embed version `LDFLAGS` (`make bin-homectl`) and run `npm ci`, and replaced bare `jq` in `scripts/install-mcp.sh` with a comment-preserving JSONC parser ([control-2bi]).

### Fixed
- **Legacy `sonos_cache.json` Zero-Value `IsRenderer` Bug:** Added `sonos.NormalizeDevice` across `LoadCache`, `SaveCache`, `mcp-sonos`, CLI, and REST handlers so pre-`48551fc` cached speakers (`Move 2`, `Play:1`, `Play:3`, `Arc`, `Port`) no longer zero-value `IsRenderer=false` and block playback or volume commands ([control-o15]).
- **Cross-Platform `XDG_CONFIG_HOME` & Cache Directory Creation:** Honored `XDG_CONFIG_HOME` across macOS and Linux in `pkg/config.ConfigDir()` and `core.XDGStorage.Dir()`, and ensured `leap.SaveCache` and `config.SaveNicknames` create the configuration directory before writing.
- **Live Camera MJPEG Stream Timeout:** Cleared the server-wide 30-second `WriteTimeout` on `/api/security/stream` via `http.ResponseController` so continuous RTSP-to-MJPEG streams no longer terminate after 30 seconds ([control-gqf]).
- **GENA Listener Port Lifecycle:** Added `http.Server` timeouts and `Close()` / `Stop()` shutdown to `sonos.GENAListener` and wired cleanup on TUI exit ([control-gqf]).

### Security
- **Lutron LEAP mTLS CA Verification:** Enforced `VerifyPeerCertificate` against `lutron_ca.crt` (`MinVersion: TLS 1.2`) on IP-dialed bridge connections instead of accepting unverified self-signed peers ([control-gqf]).
- **HTTP Gateway CSRF, SSRF & Payload Bounds:** Wrapped all mutating `POST` routes in `homectl serve` with `requireLocalOrigin` and `64 KiB` `http.MaxBytesReader` limits; enforced unicast `validateDeviceIP` validation across all device endpoints; blocked hostname SSRF and restricted response headers on `/api/sonos/art`; gated `/api/debug/lutron` behind `--debug`; and capped UPnP SOAP (`4 MiB`), GENA `NOTIFY` (`1 MiB`), and art proxy (`10 MiB`) reads ([control-i16], [control-gqf]).
- **Upstream CVE Remediation & Action Pinning:** Patched `astro` (`7.4.12`, `GHSA-r3h5-4585-7x3w`), `sharp` (`0.35.5`), `vite` (`7.3.8`), and Go `1.26.11` stdlib advisories, and pinned all GitHub Actions to immutable commit SHAs ([control-i16], [control-601], [control-2bi]).

## [0.3.0] - 2026-10-06

_Feature release introducing unified build versioning, Sonos S1/S2 hardware classification, queue management suite, configurable API host binding, and expanded test coverage._

### Added
- **Unified Build Versioning:** Added `pkg/version` package, `homectl version` CLI command (`--json` support), root `--version` flag, and dynamic `-ldflags` version/commit/timestamp injection across `homectl`, `mcp-sonos`, and `sync-skills` ([control-yyx]).
- **Sonos S1/S2 Generation Classification & Guardrails:** Added hardware generation detection (`S1` vs `S2`) via `<swGen>` UPnP descriptor inspection and legacy model heuristic fallbacks, non-renderer bridge filtering (`BR100`, `ZB100`, `CR100/200`, `WD100`), and automatic rejection of invalid cross-generation grouping or playback on audio-incapable devices ([control-f1l]).
- **Sonos Group Join & Leave Operations:** Added CLI commands `homectl sonos join <source> <target>` and `homectl sonos leave <speaker>`, exposed via `sonos_control` with action validation and cross-generation protection.
- **Configurable API Server Host & Tailscale Guidance:** Added `-H / --host` flag and `api_host` config setting to `homectl serve` with automated Tailscale interface detection, loopback confinement, and 0.0.0.0 security advisories ([control-nxx]).
- **Sonos Queue Management Suite:** Added `sonos_queue_edit` MCP tool and CLI subcommands `homectl sonos queue-remove`, `queue-clear`, and `queue-reorder` (with `--as-next` convenience and `--dry-run`), providing local queue editing via UPnP `RemoveTrackRangeFromQueue`, `RemoveAllTracksFromQueue`, and `ReorderTracksInQueue` ([control-znc], [control-6ht], [control-s5y]).
- **Sonos Queue Playback Modes:** Added playback mode controls (shuffle, repeat mode, and crossfade) to `sonos_queue_edit` MCP tool and CLI `homectl sonos queue-mode` with state preservation across coordinator transitions ([control-abh]).
- **Multi-Module Test Runner:** Updated `Makefile` test target to run test suites across the root workspace and submodules (`modules/core`, `modules/sonos`) in one command ([control-g7s]).
- **Discovery Packages Test Coverage:** Added unit test suites for `pkg/discovery` (concurrent aggregation, provider isolation, context cancellation), `pkg/onvif` (WS-Discovery probe matches and scopes), and `pkg/miio` (handshake packet parsing) ([control-6te]).

### Changed
- **Go Reliability & Readability Standards:** Modernized codebase with `t.Context()` and `t.Setenv()` in tests, standardized canonical `got != want` assertions, eliminated unbounded `io.ReadAll` in favor of checked stream decoders, and updated configuration access to `pkg/config.Path` ([control-xck], [control-9mf], [control-a85], [control-6hw], [control-0v7]).
- **LEAP Client Initialization:** Eliminated side-effecting file operations from `pkg/leap` `init()`, replacing with lazy `sync.Once` logger initialization and dynamic logger injection (`SetLogger`) ([control-4cv]).
- **IPv6 Link-Local Rejection:** Enforced IoT guideline link-local IPv6 rejection (`ip.IsLinkLocalUnicast()`) across LEAP mDNS discovery ([control-4cv]).
- **Isolated HTTP Server Architecture:** Replaced global `http.DefaultServeMux` bindings in `homectl serve` with isolated `http.NewServeMux()`, explicit read/write timeouts, and graceful shutdown via context cancellation ([control-4h2]).
- **MCP Server Implementation Version:** Aligned `mcp-sonos` server registration version with unified project release version `0.3.0` ([control-yyx]).

## [0.2.0] - 2026-09-05

_Major architectural release introducing disaggregated Go modules, standalone Agent Plugins (MCP), Catppuccin Astro Starlight documentation, and robust audio stream management._

### Added
- **Agent Plugins & MCP Server:** Implemented standalone `cmd/mcp-sonos` stdio server with 11 token-optimized tools (`sonos_list_speakers`, `sonos_get_now_playing`, `sonos_get_topology`, `sonos_control`, `sonos_set_volume`, `sonos_list_favorites`, `sonos_play_favorite`, `sonos_play_stream`, `sonos_add_to_queue`, `sonos_get_queue`, `sonos_list_services`) adhering to MCP SEP-2106 object return schemas ([control-ro4.7], [control-ro4.10], [control-18l.6], [control-ul9]).
- **Sonos Soundscape Skill:** Packaged canonical `skills/sonos-soundscape/` with deterministic metadata compression script (`summarize_metadata.py`) delivering ~94% prompt token savings, volume boundaries, and error recovery protocols ([control-ro4.8]).
- **Astro Starlight Documentation Site:** Scaffolded complete documentation site under `docs/` themed with official `@catppuccin/starlight` (Mocha + Sky), featuring 30 documentation pages, lightbox image zoom (`starlight-image-zoom`), and automated GitHub Pages deployment on push.
- **Architecture Diagrams (Graphviz):** Added 6 system and vertical `.dot` diagrams with automated `.webp` compilation toolchain via `make diagrams`.
- **Audio Streaming & Cloud Favorites:** Enabled browsing and launching cloud playlists/stations from Spotify, Apple Music, and Sonos Radio via `ContentDirectory:Browse("FV:2")`, plus direct web audio streaming via `SetAVTransportURI` ([control-18l.1], [control-18l.3]).
- **Queue Inspection, Seeking & Now-Playing Enrichment:** Added `homectl sonos queue` for paginated playback queue inspection, `homectl sonos seek` for track jumping and time seeking (`[H:]MM:SS`), exposed `seek_track` and `seek_time` actions on `sonos_control`, and enriched `sonos_get_now_playing` and CLI `now-playing` with coordinator `queue_length` and `media_uri` via `GetMediaInfo` ([control-ul9], [control-mdo], [control-b79]).
- **Container Favorites Queue Replacement:** Implemented automatic 4-step queue replacement protocol for cloud container playlists (Spotify, YouTube Music Liked Music, Apple Music) when invoking `PlayFavorite`.
- **Structured JSON & Dry-Run Flags:** Added `--json` flag to `list`, `sonos`, and `discover` commands and `--dry-run` simulation to mutating actions (`set level`, `set all`, `sonos volume`) ([control-4iw.4], [control-4iw.5]).
- **Dual Manifests & Packaging Tooling:** Automated skill mirroring via `cmd/sync-skills` generating dual `mcp.json` and `opencode.jsonc` manifests with CI consistency verification gate (`make check-skills`) ([control-ro4.19], [control-ro4.21]).
- **License:** Added official Apache License Version 2.0 (`LICENSE`).

### Changed
- **Monorepo Architecture:** Disaggregated monolithic structure into a multi-module workspace (`go.work`) with interface-only `modules/core` and domain `modules/sonos` ([control-ro4.1], [control-ro4.3]).
- **Stereo-Pair Follower Resolution:** Automatically redirects follower speaker queries to authoritative group coordinators, eliminating false-positive empty track status ([control-84r]).
- **Bridge IP Resolution:** Replaced hardcoded default IP with strict precedence: CLI flag > env var > config.json > cache > mDNS discovery ([control-4iw.6]).
- **Concurrency & Discovery:** Converted camera discovery to concurrent port 554 scanning to prevent mDNS starvation ([control-g50]), and added SSDP M-SEARCH fallback for Sonos on macOS ([control-ra2]).
- **Error Propagation:** Converted Cobra CLI commands from `log.Fatalf` to idiomatic `RunE` returning wrapped errors (`%w`).

### Fixed
- **TUI Data-Loss Bug:** Fixed `saveNicknames()` in `pkg/tui/tui.go` which previously initialized an empty map and wiped `nicknames.json`.
- **Format String Error:** Corrected `cmd/list.go` printf formatting to properly display zone brightness percentages.
- **Error 701 Self-Healing:** Added automatic local queue and radio restoration when resuming stopped or unjoined speakers ([control-f1l.18]).
- **SSRF Hardening in Art Proxy:** Added strict IP parsing, loopback/link-local/metadata blocking, and 5-second timeouts to `/api/sonos/art`.
- **Tool Package Collision:** Added `//go:build ignore` to one-off diagnostic tools in `tools/` resolving `go vet ./...` package conflicts.

### Security
- **PII Scrubbing & State Isolation:** Purged all historical MAC addresses, serial numbers, and physical entryway placements across 57 commits using `git-filter-repo`. Established gitignored `local/` directory for physical hardware inventories ([control-b81]).
- **Config Permissions:** Hardened directory permissions in `pkg/config.EnsureDir()` to `0700`.

---

## [0.1.0] - 2025-12-31

### Added
- Compose Video/Cast section with real-time status in Web UI ([control-wlu]).
- Google Cast playback and volume controls in Web UI ([control-aqv]).
- Google Cast "Now Playing" status parsing ([control-tkc]).

---

## [0.0.1] - 2025-12-28

### Added
- Lit Web UI dashboard with dynamic card themes for light levels ([control-9d7], [control-26a]).
- Sonos transport and volume controls in Web UI ([control-f5z]).
- Bubble Tea interactive Terminal UI (TUI) with split-screen details ([control-ibt], [control-1cg]).
- Real-time UPnP GENA event listener and subscriptions for Sonos ([control-f1l.11], [control-f1l.12]).
- Unified Go-native discovery engine for mDNS, SSDP, and RTSP ([control-f1l.4]).
- XDG Base Directory configuration storage under `~/.config/homectl/` ([control-4ye]).

### Fixed
- Fixed concurrency panic in LEAP client during batch requests ([control-1nq]).
- Fixed Sonos volume progress bar flicker on TUI refresh ([control-9os]).
- Resolved Sonos 402 Invalid Args SOAP error ([control-us2]).

---

## [0.0.0] - 2025-12-27

### Added
- Core Go LEAP client for Lutron Caseta / RA2 Select ([control-z3s]).
- Scaffolded Cobra CLI (`list`, `set`, `discover`) ([control-bm3]).
- Master "All Lights" control in CLI and TUI ([control-45p]).
- Lutron pairing scripts and certificate helpers ([control-unc]).

[Unreleased]: https://github.com/ghchinoy/homectl/compare/v0.5.0...HEAD
[0.5.0]: https://github.com/ghchinoy/homectl/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/ghchinoy/homectl/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/ghchinoy/homectl/releases/tag/v0.3.0
