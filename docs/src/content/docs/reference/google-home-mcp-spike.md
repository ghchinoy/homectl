---
title: "Research Spike: Google Home MCP Client Integration"
description: Architectural and technical feasibility evaluation of connecting homectl as an MCP client to the Google Home MCP server (https://home.googleapis.com/mcp).
---

## 1. Executive Summary & Verdict

Today `homectl` operates primarily as an **MCP server** (exposing local LAN verticals such as `mcp-sonos` and `mcp-roborock` over stdio) alongside a local-first CLI, TUI, and Web UI. Google's **Home MCP server** (`https://developers.home.google.com/mcp/home`) inverts that relationship: it exposes a user's Google Home structures, Matter devices, Nest hardware, real-time trait states, actions, and event/camera history over a remote **Streamable HTTP MCP endpoint** (`https://home.googleapis.com/mcp`).

### Verdict: **Feasible (Zero New Go Dependencies) — Recommended as an Opt-In Cloud Complement**

* **SDK Readiness:** `homectl` already pins `github.com/modelcontextprotocol/go-sdk v1.9.1` and `golang.org/x/oauth2 v0.38.0` in `go.mod`. The Go SDK already ships both `mcp.StreamableClientTransport` (2025-03-26 Streamable HTTP spec) and `auth.AuthorizationCodeHandler` with SEP-2352 preregistered-client issuer pinning and pluggable `oauth2.TokenSource` persistence.
* **Best Architectural Fit:** Integrate `homectl` as an **opt-in MCP client** (`modules/googlehome`) feeding the `homectl` CLI, REST API, and Web UI for **cloud-only / Google Home–managed hardware** (Nest thermostats, Nest cameras and camera event history summaries, cloud-linked Matter devices, and hardware whose local RTSP/LAN APIs are locked down).
* **Local-First Principle Preserved:** Google Home MCP must **complement, never replace**, direct LAN verticals (Lutron LEAP, Sonos UPnP/SOAP, Cast V2, Roborock LAN, Qolsys C4). Direct LAN control remains lower-latency, offline-resilient, and free of third-party subscription prerequisites.

---

## 2. Google Home MCP Server Profile

Google publishes two distinct MCP offerings under the Google Home ecosystem:

| Server | Target Audience | Auth Modes | Purpose |
| :--- | :--- | :--- | :--- |
| **Home MCP** (`https://home.googleapis.com/mcp`) | Personal users & smart home clients | **OAuth 2.0 user-delegated** (`home.platform.v2`) | Inspect structures/rooms/devices, read real-time trait state, query event/camera history, execute device actions. |
| **Home Developer MCP** | Smart home developers | Unauthenticated, API key, or OAuth/ADC | Search indexed Home Developer / Matter / OpenThread docs and inspect Cloud-to-cloud integration diagnostics. |

This spike evaluates **Home MCP** (`https://home.googleapis.com/mcp`).

### 2.1 Transport & OAuth Contract

* **Endpoint:** `https://home.googleapis.com/mcp`
* **Transport:** MCP **Streamable HTTP** (`streamable-http`)
* **OAuth 2.0 Scope:** `https://www.googleapis.com/auth/home.platform.v2`
* **Authorization Model:** User-delegated OAuth 2.0 Authorization Code flow using a preregistered Google Cloud **Web application** OAuth client ID and client secret with an explicit authorized redirect URI (for local/CLI clients, a pinned loopback URI such as `http://127.0.0.1:8989/oauth/callback`).

### 2.2 Core Upstream Tool Surface

The Google Home MCP server exposes a compact, high-leverage tool catalog designed around a discover → inspect → act workflow:

| Upstream MCP Tool | Role | Notes for `homectl` |
| :--- | :--- | :--- |
| `list_homes` | Enumerates authorized Google Home structures | Maps to structure selector / `default_home_id` config. |
| `list_home_resources` | Lists rooms, devices, traits, attributes, and command schemas | Primary inventory source; cacheable with short TTL to reduce cloud round-trips. |
| `list_home_states` | Fetches live connectivity and current trait states | Backs `homectl google-home status` and Web UI state polling. |
| `run_home_actions` | Executes parameterized device commands using discovered schemas | Mutating path; must honor `--dry-run`, `read_only` mode, and `requireLocalOrigin`. |
| `list_home_history` | Queries chronological event logs, telemetry, and camera activity summaries | High-value capability `homectl` does not currently have locally (especially for cloud-locked cameras). |
| `list_automations` / `save_automation` | Reads and persists automation structures (availability varies during preview) | Out of scope for Phase 1; evaluate once out of Early Access. |

### 2.3 Prerequisites & Early Access Constraints

Before adopting Home MCP in production, operators must account for four upstream constraints:

1. **Subscription Requirement:** Early Access requires an active **Google Home Premium Advanced** subscription (initially US / English).
2. **User-Owned GCP Project:** Each self-hosted operator must create a Google Cloud project, enable the Home API (`homedevelopers.googleapis.com`), configure an External OAuth consent screen, and create a Web application OAuth client with a matching loopback redirect URI.
3. **Built-in Platform Safety Restrictions:** Google enforces server-side guardrails restricting high-risk mutations (such as unlocking exterior doors) from autonomous tool calls.
4. **Preview Evolution:** As an Early Access preview, tool schemas, automation support, rate limits, and response latencies may change without long deprecation windows. `homectl` should parse tool outputs defensively and inspect `tools/list` dynamically rather than hardcoding fragile assumptions.

---

## 3. Technical Feasibility with `modelcontextprotocol/go-sdk`

`homectl`'s root `go.mod` already includes `github.com/modelcontextprotocol/go-sdk v1.9.1` and `golang.org/x/oauth2 v0.38.0` (currently indirect; promoting to direct adds zero new third-party dependencies).

### 3.1 Verified SDK Primitives

Inspection of `go-sdk v1.9.1` confirms every client primitive required for Google Home MCP is already built in:

* **`mcp.NewClient` + `mcp.StreamableClientTransport`:**
  * `Endpoint: "https://home.googleapis.com/mcp"`
  * `OAuthHandler: auth.OAuthHandler` — automatically attaches Bearer tokens from `TokenSource(ctx)` and triggers `Authorize(ctx, req, resp)` on `401`/`403` with a single automatic retry.
  * `DisableStandaloneSSE: true` — ideal for short-lived CLI commands (`homectl google-home devices`, `history`, `action`) so invocations do not open an unnecessary persistent `GET` SSE stream.
  * `HTTPClient` — defaults to same-origin-only redirect safety; can be given explicit timeouts and TLS bounds.
  * `MaxEventSize` — bounds SSE frame memory when standalone SSE is enabled.
* **`auth.NewAuthorizationCodeHandler(auth.AuthorizationCodeHandlerConfig)`:**
  * `PreregisteredClient: &oauthex.ClientCredentials{ClientID, ClientSecretAuth: &oauthex.ClientSecretAuth{ClientSecret}, Issuer: "https://accounts.google.com"}` — pins credentials to Google's issuer per **SEP-2352**, preventing credential leakage if a misconfigured endpoint advertises a spoofed authorization server.
  * `RedirectURL` — pinned loopback URI (`http://127.0.0.1:8989/oauth/callback`).
  * `AuthorizationCodeFetcher` — receives `auth.AuthorizationArgs{URL}` so `homectl` can bind a one-shot loopback HTTP listener, validate the OAuth `state` parameter, and return the authorization code.
  * `RequestRefreshToken: true` + `ScopeFilter` — controls requested scopes and refresh-token negotiation.
  * `InitialTokenSource` & `NewTokenSource` — hooks directly into a persisting `oauth2.TokenSource` wrapper backed by `modules/core.Storage` (`google_home_token.json`, mode `0600`).

### 3.2 Reference Client Wiring Sketch

```go
creds := &oauthex.ClientCredentials{
	ClientID: cfg.ClientID,
	ClientSecretAuth: &oauthex.ClientSecretAuth{
		ClientSecret: cfg.ClientSecret,
	},
	Issuer: "https://accounts.google.com",
}

oauthHandler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
	PreregisteredClient:      creds,
	RedirectURL:              cfg.RedirectURL, // e.g. "http://127.0.0.1:8989/oauth/callback"
	AuthorizationCodeFetcher: loopbackAuthCodeFetcher,
	RequestRefreshToken:      true,
	InitialTokenSource:       persistedTokenSource, // nil during initial login
	NewTokenSource:           wrapPersistingTokenSource(store),
	Client:                   &http.Client{Timeout: 15 * time.Second},
})
if err != nil {
	return nil, err
}

transport := &mcp.StreamableClientTransport{
	Endpoint:             cfg.Endpoint, // "https://home.googleapis.com/mcp"
	OAuthHandler:         oauthHandler,
	DisableStandaloneSSE: true, // CLI request-response mode
	HTTPClient:           &http.Client{Timeout: 30 * time.Second},
}

client := mcp.NewClient(&mcp.Implementation{Name: "homectl", Version: version.Version}, nil)
session, err := client.Connect(ctx, transport, nil)
```

### 3.3 OAuth Edge Cases to Verify in Live Prototype

Two Google OAuth nuances must be validated against live `https://home.googleapis.com/mcp` during Phase 0:

1. **Refresh Token Issuance (`offline_access` vs. `access_type=offline`):** `AuthorizationCodeHandler` appends `offline_access` when advertised in the authorization server's `scopes_supported`. Google's OAuth 2.0 endpoint historically requires `access_type=offline` (and `prompt=consent` on initial grant) on the authorization URL to mint a `refresh_token`. If Google omits `refresh_token` under `offline_access` alone, `AuthorizationCodeFetcher` can append `access_type=offline&prompt=consent` to `args.URL` before opening the browser, or `homectl` can use a direct `golang.org/x/oauth2` + `google.Endpoint` `OAuthHandler` implementation (~60 lines) with identical `core.Storage` persistence.
2. **Headless / Remote Server Login:** On a Linux systemd host (where no local browser runs), `homectl google-home login --no-browser` should print the authorization URL so the operator can complete consent in a workstation browser and either forward the loopback port (`ssh -L 8989:127.0.0.1:8989 <host>`) or paste the redirected callback URL (`--paste-callback`) to extract `code` and `state`.

---

## 4. Architecture Options & Comparison

```text
+-------------------------------------------------------------------+
|               homectl CLI  /  TUI  /  Web UI (Lit)                |
+-------------------------------------------------------------------+
                 |                                |
                 | Direct LAN (Authoritative)     | Opt-In Cloud Complement
                 v                                v
+----------------------------------+   +----------------------------+
| Local Verticals (LAN)            |   | modules/googlehome         |
| • Lutron LEAP (:8081)            |   | (go-sdk MCP Client +       |
| • Sonos UPnP/SOAP (:1400)        |   |  OAuth 2.0 TokenStore)     |
| • Cast V2 (:8009)                |   +----------------------------+
| • Roborock LAN (:58866/:58867)   |                 |
| • Qolsys C4 (:12345)             |                 | Streamable HTTP +
| • RTSP Cameras (:554)            |                 | Bearer Token
+----------------------------------+                 v
                                       +----------------------------+
                                       | Google Home MCP Server     |
                                       | https://home.googleapis.   |
                                       | com/mcp                    |
                                       +----------------------------+
```

| Option | Description | Pros | Cons / Risks | Verdict |
| :--- | :--- | :--- | :--- | :--- |
| **Option A: `homectl` as MCP Client (`modules/googlehome`)** | `homectl` calls `https://home.googleapis.com/mcp` via `go-sdk` to power `homectl google-home` CLI, `/api/google-home/*` REST, and Web UI cards. | Single Go binary, zero new deps, brings Nest/Matter/history into `homectl` dashboard & scripts, avoids MCP-over-MCP hop for AI agents. | Requires per-operator GCP OAuth client + Home Premium Advanced subscription; cloud latency. | **Recommended** |
| **Option B: Stdio MCP Proxy (`cmd/mcp-googlehome`)** | Re-expose Google Home MCP tools locally over stdio from `homectl`. | Bridges stdio-only agents; could filter/deduplicate devices and shrink raw payloads. | Redundant for modern agents (Antigravity, Claude, OpenCode) that connect to Streamable HTTP natively; adds maintenance surface and token-budget overlap. | **Defer** (only if stdio-only bridge or token trimming is needed later) |
| **Option C: Google Smart Device Management (SDM) REST API** | Call legacy Nest SDM REST endpoints instead of Home MCP. | Mature REST JSON schema. | Nest-only (excludes Matter and Works-with-Google-Home devices), requires $5 Google Device Access registration and Cloud Pub/Sub for events. | **Not Recommended** |

---

## 5. Local-First Deduplication & Conflict Policy

Households running `homectl` often have Lutron, Sonos, Cast, or Roborock devices linked into Google Home as well. Unfiltered enumeration via `list_home_resources` would display duplicate devices in the Web UI and risk conflicting state updates.

To preserve `homectl`'s local-first architecture:

1. **LAN Is Authoritative:** Local LAN modules always take precedence for devices managed directly by `homectl`. Never silently reroute a failed local LAN mutation to the Google Home cloud API.
2. **Explicit Provenance Tagging:** Every Google Home device, state record, and history event returned by CLI `--json` or `/api/google-home/*` must carry `"source": "google_home"` and its Google Home `structure_id` / `device_id`.
3. **Configurable Deduplication Filters:** Support allow/deny filters in `config.json` (e.g., `exclude_manufacturers: ["Lutron", "Sonos", "Roborock"]` or `exclude_device_ids: [...]`) so operators can surface strictly complementary hardware (Nest thermostats, Nest cameras/history, cloud-only Matter plugs) without cluttering the dashboard.
4. **Server-Side TTL Caching in `homectl serve`:** Cache `list_homes` and `list_home_resources` for e.g. 5 minutes (with manual refresh endpoint) and coalesce `list_home_states` polling (e.g. 15–30s TTL) so multiple open browser tabs do not exhaust Google Cloud OAuth/API quotas.

---

## 6. Proposed Configuration, Module & CLI Surface

### 6.1 Configuration (`~/.config/homectl/config.json`)

Credentials and policy knobs live in XDG `config.json`, while mutable OAuth tokens live in a separate `0600` file (`~/.config/homectl/google_home_token.json`) so `config.json` stays clean and easy to manage:

```json
{
  "google_home": {
    "enabled": false,
    "endpoint": "https://home.googleapis.com/mcp",
    "client_id": "YOUR_GCP_OAUTH_CLIENT_ID.apps.googleusercontent.com",
    "client_secret": "YOUR_GCP_OAUTH_CLIENT_SECRET",
    "redirect_url": "http://127.0.0.1:8989/oauth/callback",
    "default_home_id": "",
    "read_only": true,
    "exclude_manufacturers": ["Lutron", "Sonos", "Roborock"]
  }
}
```

### 6.2 Module Layout (`modules/googlehome`)

Following the `AGENTS.md` multi-module pattern (`modules/core`, `modules/sonos`, `modules/roborock`):

* `modules/googlehome/go.mod` — standalone module depending on `modules/core`, `github.com/modelcontextprotocol/go-sdk`, and `golang.org/x/oauth2`.
* `modules/googlehome/oauth.go` — `core.Storage`-backed persisting `TokenSource` (`0600` permissions), SEP-2352 `ClientCredentials`, and loopback / `--paste-callback` login helper.
* `modules/googlehome/client.go` — typed Go wrapper over `mcp.ClientSession` (`ListHomes`, `ListResources`, `ListStates`, `ListHistory`, `RunActions`, `ListTools`) with defensive JSON decoding and TTL caching.
* `modules/googlehome/client_test.go` — deterministic unit tests running a local `httptest.Server` hosting a real `mcp.NewStreamableHTTPHandler` (from `go-sdk`), verifying OAuth bearer headers, `401` retry, tool invocation, `read_only` blocking, and manufacturer deduplication with zero network access.

### 6.3 Agent-Aware CLI Commands

```bash
homectl google-home login [--no-browser] [--paste-callback]
homectl google-home logout
homectl google-home status [--json]
homectl google-home homes [--json]
homectl google-home devices [--home <id>] [--include-local-duplicates] [--json]
homectl google-home history [--home <id>] [--since 24h] [--json]
homectl google-home action --device <id> --command <name> [--params '{...}'] [--dry-run] [--json]
```

* **`--dry-run` Mandatory on `action`:** Resolves the target device and validates parameters against the cached `list_home_resources` schema, printing the exact `run_home_actions` payload without invoking the remote mutation.
* **`read_only: true` Default:** Blocks `run_home_actions` both in CLI and REST until the user explicitly opts in (`"read_only": false`).

---

## 7. Security, Privacy & Fiduciary Guardrails

Aligned with `homectl` privacy standards (`AGENTS.md §7`) and W3C User Agent duties:

1. **Opt-In Cloud Boundary:** Disabled by default (`enabled: false`). When disabled, `homectl` performs zero DNS lookups or HTTPS requests to `googleapis.com`.
2. **Issuer Pinning & Redirect Safety:** Pin `oauthex.ClientCredentials.Issuer` to `https://accounts.google.com` and retain same-origin `CheckRedirect` on the MCP HTTP client.
3. **Secret Hygiene:** Persist OAuth tokens with `0600` permissions in XDG config storage (`core.Storage`), never emit `client_secret`, `access_token`, or `refresh_token` in logs, `--json` output, or HTTP error responses, and never commit real structure IDs, device IDs, or OAuth credentials.
4. **Origin & Payload Guards on Web API:** Any future `/api/google-home/action` endpoint must be wrapped with `requireLocalOrigin` and `http.MaxBytesReader` (matching existing `/api/lutron/*` and `/api/sonos/*` routes).
5. **Clean Revocation:** `homectl google-home logout` securely deletes `google_home_token.json` and prints the Google Account third-party access revocation URL.

---

## 8. Phased Implementation Roadmap

1. **Phase 0 — Live Protocol & OAuth Verification (1–2 hours, manual prerequisite):**
   * Configure a test GCP project with `homedevelopers.googleapis.com` enabled and a loopback Web OAuth client.
   * Verify live `tools/list` schemas on `https://home.googleapis.com/mcp`, confirm whether Google requires `access_type=offline&prompt=consent` alongside `RequestRefreshToken: true`, and capture sanitized fixture responses for mock tests.
2. **Phase 1 — Read-Only Client Vertical (`modules/googlehome` + CLI):**
   * Implement `modules/googlehome` with `StreamableClientTransport`, `0600` token store, `httptest` mock MCP server tests, and CLI `login`, `logout`, `homes`, `devices`, `status`, and `history` (`--json`).
3. **Phase 2 — Controlled Mutations (`action` + `--dry-run` + `read_only` gate):**
   * Implement schema-validated `run_home_actions` wrapper with mandatory `--dry-run` preview and explicit `read_only: false` opt-in.
4. **Phase 3 — Web UI & REST Integration:**
   * Add TTL-cached `/api/google-home/*` endpoints in `cmd/serve.go`, deduplication filters (`exclude_manufacturers`), and an opt-in Lustrous `<google-home-card>` (with thermostat/sensor states and recent event/camera history summaries) in `ui/`.
