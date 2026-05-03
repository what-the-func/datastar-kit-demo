package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"log"
	"net/http"
	"sync"

	kit "github.com/mark3labs/kit/pkg/kit"
	datastar "github.com/starfederation/datastar-go/datastar"
)

// ----- Per-session chat state -------------------------------------------------

type Message struct {
	ID   string
	Role string // "user" or "assistant"
	Text string
}

// Event sent on a session's update channel. Kind tells the SSE handler whether
// to append a brand-new bubble or replace an existing one in place.
type Event struct {
	Kind string // "new" or "update"
	Msg  Message
}

// session holds everything a single browser tab needs.
type session struct {
	id     string
	mu     sync.Mutex
	host   *kit.Kit  // its own LLM agent (and conversation memory)
	idGen  uint64    // bubble id counter for this session
	events chan Event // unbuffered-ish stream to the SSE handler
}

func newSession(ctx context.Context, id string) (*session, error) {
	host, err := kit.New(ctx, &kit.Options{
		Model:            "opencode/kimi-k2.5",
		SystemPrompt:     "You are a friendly assistant. Keep replies short and clear.",
		DisableCoreTools: true, // chat-only — no file/bash tools
		SkipConfig:       true, // ignore ~/.kit.yml and ./.kit.yml
		NoSkills:         true, // don't load skills
		NoExtensions:     true, // don't load Yaegi extensions
		NoContextFiles:   true, // don't auto-load AGENTS.md
		NoSession:        true, // ephemeral; don't persist to disk
		Quiet:            true,
	})
	if err != nil {
		return nil, err
	}
	return &session{
		id:     id,
		host:   host,
		events: make(chan Event, 64),
	}, nil
}

func (s *session) nextID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idGen++
	return fmt.Sprintf("m-%d", s.idGen)
}

func (s *session) send(e Event) {
	select {
	case s.events <- e:
	default: // drop if the client isn't reading fast enough
	}
}

// ----- Session store ----------------------------------------------------------

type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*session
}

func newSessionStore() *sessionStore {
	return &sessionStore{sessions: map[string]*session{}}
}

func (s *sessionStore) get(id string) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

func (s *sessionStore) create(ctx context.Context) (*session, error) {
	id := newSessionID()
	sess, err := newSession(ctx, id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()
	return sess, nil
}

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// sessionFromCookie returns the session for this request, or nil if the
// cookie is missing or unknown. Use this from /updates and /messages, which
// expect a session to already exist (created by GET /).
func (s *sessionStore) sessionFromCookie(r *http.Request) *session {
	c, err := r.Cookie("session_id")
	if err != nil {
		return nil
	}
	sess, _ := s.get(c.Value)
	return sess
}

// ----- HTML rendering ---------------------------------------------------------

// renderMessage returns a single message bubble. The id is stable so we can
// patch it in place as the assistant streams tokens.
func renderMessage(m Message) string {
	align, bubble, label := "justify-start", "bg-slate-800", "Assistant"
	if m.Role == "user" {
		align, bubble, label = "justify-end", "bg-indigo-600", "You"
	}
	return fmt.Sprintf(`<div id="%s" class="flex %s">
  <div class="max-w-[80%%] rounded-2xl px-4 py-2 %s">
    <div class="text-xs opacity-60 mb-1">%s</div>
    <div class="whitespace-pre-wrap">%s</div>
  </div>
</div>`, m.ID, align, bubble, label, html.EscapeString(m.Text))
}

const indexHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>Datastar AI Chat</title>
  <script src="https://cdn.tailwindcss.com"></script>
  <script type="module" src="https://cdn.jsdelivr.net/gh/starfederation/datastar@v1.0.1/bundles/datastar.js"></script>
</head>
<body class="bg-slate-900 text-slate-100 min-h-screen flex flex-col"
      data-init="@get('/updates')">

  <header class="p-4 border-b border-slate-700">
    <h1 class="text-xl font-semibold">🤖 Datastar AI Chat</h1>
  </header>

  <main id="messages" class="flex-1 overflow-y-auto p-4 space-y-3 max-w-3xl w-full mx-auto">
    <!-- messages stream in here from /updates -->
  </main>

  <footer class="sticky bottom-0 border-t border-slate-700 bg-slate-900 p-4">
    <form class="max-w-3xl mx-auto flex gap-2"
          data-signals="{input: ''}"
          data-on:submit="@post('/messages'); $input = ''">
      <input type="text"
             data-bind:input
             placeholder="Ask anything..."
             class="flex-1 rounded-lg bg-slate-800 px-4 py-2 outline-none focus:ring-2 focus:ring-indigo-500"
             autofocus />
      <button type="submit"
              class="rounded-lg bg-indigo-600 hover:bg-indigo-500 px-4 py-2 font-medium">
        Send
      </button>
    </form>
  </footer>
</body>
</html>`

// ----- HTTP handlers ----------------------------------------------------------

func indexHandler(store *sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// mux.HandleFunc("/", …) matches every path that doesn't have a more
		// specific handler (e.g. /favicon.ico). We only want to serve the index
		// page — and create a new session — for the actual root.
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}

		// Every page view starts a brand-new session: fresh kit instance,
		// fresh conversation memory, fresh empty UI.
		sess, err := store.create(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "session_id",
			Value:    sess.id,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(indexHTML))
	}
}

// /updates — long-lived SSE stream for ONE session. All DOM updates happen here.
func updatesHandler(store *sessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := store.sessionFromCookie(r)
		if sess == nil {
			http.Error(w, "no session — reload the page", http.StatusBadRequest)
			return
		}
		sse := datastar.NewSSE(w, r)

		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-sess.events:
				switch ev.Kind {
				case "new":
					_ = sse.PatchElements(renderMessage(ev.Msg),
						datastar.WithSelector("#messages"),
						datastar.WithMode(datastar.ElementPatchModeAppend))
				case "update":
					_ = sse.PatchElements(renderMessage(ev.Msg))
				}
			}
		}
	}
}

// /messages — accepts a new user message, kicks off the AI response.
func messagesHandler(store *sessionStore) http.HandlerFunc {
	type incoming struct {
		Input string `json:"input"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		sess := store.sessionFromCookie(r)
		if sess == nil {
			http.Error(w, "no session — reload the page", http.StatusBadRequest)
			return
		}

		var in incoming
		if err := datastar.ReadSignals(r, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Input == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// 1. Show the user's message immediately.
		sess.send(Event{Kind: "new", Msg: Message{
			ID:   sess.nextID(),
			Role: "user",
			Text: in.Input,
		}})

		// 2. Add an empty assistant bubble we'll stream tokens into.
		assistant := Message{
			ID:   sess.nextID(),
			Role: "assistant",
			Text: "",
		}
		sess.send(Event{Kind: "new", Msg: assistant})

		// 3. Run the LLM in the background; patch the bubble per token.
		go func() {
			unsub := sess.host.OnMessageUpdate(func(e kit.MessageUpdateEvent) {
				assistant.Text += e.Chunk
				sess.send(Event{Kind: "update", Msg: assistant})
			})
			defer unsub()

			if _, err := sess.host.Prompt(context.Background(), in.Input); err != nil {
				assistant.Text += "\n\n[error: " + err.Error() + "]"
				sess.send(Event{Kind: "update", Msg: assistant})
			}
		}()

		w.WriteHeader(http.StatusNoContent)
	}
}

// ----- main -------------------------------------------------------------------

func main() {
	store := newSessionStore()

	mux := http.NewServeMux()
	mux.HandleFunc("/", indexHandler(store))
	mux.HandleFunc("/updates", updatesHandler(store))
	mux.HandleFunc("/messages", messagesHandler(store))

	addr := ":8080"
	log.Printf("listening on http://localhost%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
