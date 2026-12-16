# homectl MCP Genkit Eval Suite (`evals/mcp`)

Standalone Go module isolating the [Genkit Go SDK](https://github.com/firebase/genkit/go) MCP host and Gemini agent evaluations from `homectl`'s core workspace (`go.work`) so `homectl`'s static binaries and root `govulncheck` remain lean.

## Two-Layer MCP Testing Strategy

| Layer | Location | Runs When | What It Verifies |
| :--- | :--- | :--- | :--- |
| **Layer 1 (Deterministic Stdio E2E)** | `tests/mcpe2e/` (root module) | Every `make test` & CI PR | Spawns compiled `mcp-sonos` & `mcp-roborock` binaries over `mcp.CommandTransport` against local mock UPnP/HTTP servers. Asserts cold-start latency, stdio cleanliness, SEP-2106 object schemas, `<=12` tool cap, prompt token budget, `ToolAnnotations`, `enum` schemas, non-null empty arrays, and DHCP IP cache refresh. |
| **Layer 2 (Genkit MCP Host + LLM Evals)** | `evals/mcp/` (isolated module) | `make test-mcp-genkit` / `make eval-mcp` | Boots `genkit.Init` + `mcp.NewMCPHost` (`StdioConfig`) loading both MCP servers simultaneously. Offline test exercises all 18 tools via Genkit's tool runner (`RunRaw`); live eval drives Gemini with `skills/*/SKILL.md` prompts to verify natural-language tool routing and safety guardrails (`>60%` volume cap, S1/S2 cross-gen refusal, Roborock `dry_run`). |

## Running Locally

### 1. Offline Genkit MCP Host Test (no API key required)
```bash
make test-mcp-genkit
# or directly:
cd evals/mcp && GOWORK=off go test -v -run TestGenkitMCPHostLoadsAndExercisesServers ./...
```

### 2. Live Gemini Agent & Skill Guardrail Evals
```bash
export GEMINI_API_KEY="your-key"
# optional model override (default: googleai/gemini-2.5-flash):
# export HOMECTL_EVAL_MODEL="googleai/gemini-2.5-flash"
make eval-mcp
```
