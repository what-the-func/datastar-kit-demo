# Datastar AI Chat — minimal demo

A tiny AI chat using **Go**, **[kit](https://github.com/mark3labs/kit) SDK**, **[Datastar](https://data-star.dev) v1**, and **Tailwind** (CDN).

Everything is server-driven. **No custom JavaScript** — just three HTTP endpoints and a handful of `data-*` attributes.

| Endpoint | Method | Purpose |
|---|---|---|
| `/` | `GET` | Serves the static HTML shell. **Mints a fresh session** on every page load and sets a `session_id` cookie. |
| `/updates` | `GET` | Long-lived SSE stream scoped to one session. **All DOM updates happen here.** Opened on page load via `data-init="@get('/updates')"`. |
| `/messages` | `POST` | Sends a new user message. Triggered by the form's `data-on:submit="@post('/messages')"`. Returns `204 No Content` — the actual UI update flows back through `/updates`. |

## How it works

1. Browser GETs `/`. The server creates a brand-new **session** (UUID + own `*kit.Kit` instance + own SSE channel) and sets a `session_id` cookie.
2. Page loads. `data-init="@get('/updates')"` fires immediately — Datastar opens an SSE connection to `/updates` carrying the cookie. The server looks up the session by cookie and starts streaming patches.
3. User types and submits. Datastar POSTs `{input: "..."}` to `/messages` (also with the cookie).
4. The server adds a user bubble + empty assistant bubble to the session's event channel, then runs `host.Prompt(...)` in a goroutine.
5. As kit streams LLM tokens via `OnMessageUpdate`, each chunk patches the assistant bubble in place — same element id, replaced via Datastar's `PatchElements` (outer mode).

```
Browser                          Server (per-session)
  │                                 │
  │ GET /  ──────────────────────►  │  create session, Set-Cookie
  │ ◄───────────────────────────    │
  │ GET /updates ──────────────►    │  long-lived SSE — DOM patches
  │ ◄═══════════════════════════    │
  │                                 │
  │ POST /messages ────────────►    │  kicks off LLM, returns 204
  │ ◄────────── 204                 │
  │ ◄═══════════════════════════    │  patches stream over /updates
```

Each page load is a brand-new chat. **Refresh = clean slate, LLM forgets.** Open in a different browser/incognito to see they're truly independent.

## The whole frontend

Three Datastar attributes carry the entire client behavior:

```html
<body data-init="@get('/updates')">
  <main id="messages">…</main>
  <form data-signals="{input: ''}"
        data-on:submit="@post('/messages'); $input = ''">
    <input data-bind:input>
    <button>Send</button>
  </form>
</body>
```

- `data-init` — run an expression once when the element is created. Opens the SSE stream on page load.
- `data-signals` — declare a reactive variable.
- `data-bind:input` — two-way bind the input's value to `$input`.
- `data-on:submit` — POST the signals JSON to `/messages`, then clear `$input`.

That's it. No `fetch()`, no JSON parsing, no event listeners, no client state.

## Run

```bash
export ANTHROPIC_API_KEY=sk-...   # or OPENAI_API_KEY, depending on your model
go run .
```

Then open <http://localhost:8080>.

The default model is `opencode/kimi-k2.5`. Change the `Model:` field in `main.go` to any kit-supported model.

## Files

- `main.go` — everything: session store, HTTP handlers, kit setup, HTML template (~250 lines).
- `.kit.yml` — local MCP server config (only used if you run `kit` interactively in this dir; the demo itself uses `SkipConfig: true`).
- `diagrams/` — SVG diagrams used in the YouTube tutorial.

## Architecture notes

- **One `*kit.Kit` per session**, not one global. Each browser session has fully isolated conversation memory.
- **No Hub, no fan-out.** Each session has its own buffered `events` channel that the SSE handler consumes directly.
- **No history replay.** A fresh page = a fresh chat. Server-side conversation memory is also reset because the session itself is new.
- **Cookies are HttpOnly + SameSite=Lax** and sent fresh on every `GET /` to avoid stale-session issues.
- **Hardcoded response: `Cache-Control: no-store`** on `/` so refresh always hits the server.

## Things to know if you want to extend this

- Concurrent prompts within one session aren't safe (one session = one kit instance). For a real app you'd queue prompts per session or use per-message kit subscriptions.
- Sessions live in memory and never expire. Add a TTL + janitor for production.
- No auth. Anyone with a valid cookie controls that session. Use a real session backend (Redis, DB) for production.
