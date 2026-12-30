// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentum-cloud/z0/internal/mcp"
	"github.com/agentum-cloud/z0/internal/model"
)

// MCPActivity represents the whole instance's operator report. Its get decision
// grants access to all tenants on the instance. No event is a stored resource.
type MCPActivity struct{ Schema }

func (MCPActivity) Unstored() bool  { return true }
func (MCPActivity) Fields() []Field { return []Field{String("transport").MaxLen(8)} }

// MCPEvent is one tool outcome or an HTTP rejection before a tool ran.
// Status is the last internal HTTP status for a tool, zero if none was received.
type MCPEvent struct {
	Sequence  uint64    `json:"sequence"`
	At        time.Time `json:"at"`
	Request   string    `json:"request"`
	Actor     string    `json:"actor,omitempty"`
	Client    string    `json:"client,omitempty"`
	Tool      string    `json:"tool"`
	Operation string    `json:"operation,omitempty"`
	Status    int       `json:"status,omitempty"`
	Result    string    `json:"result"`
}

const activityCap = 512

type activityLog struct {
	mu       sync.Mutex
	instance string
	next     uint64
	rows     []MCPEvent
	timer    *time.Timer
	closed   bool
}

// No client-supplied tool name, path, header or error message in a row.
// URLs, emails, unusually long IDs and token-shaped identifiers get a stable fingerprint.
func eventID(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 64 && !strings.HasPrefix(s, "z0") && strings.IndexFunc(s, func(c rune) bool {
		const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_"
		return !strings.ContainsRune(alphabet, c)
	}) < 0 {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return "sha256-" + hex.EncodeToString(sum[:12])
}

func (l *activityLog) expire(now time.Time, enabled bool) {
	n := 0
	for n < len(l.rows) && (!enabled || !l.rows[n].At.After(now.Add(-24*time.Hour))) {
		n++
	}
	if n > 0 {
		count := copy(l.rows, l.rows[n:])
		clear(l.rows[count:])
		l.rows = l.rows[:count]
	}
}

// Sample under the log lock. Concurrent calls may finish in a different
// order from their request timestamps. The idle timer uses this clock too.
func activityNow() time.Time { return time.Now() }

// One timer per nonempty log. An idle process may have pinned logging
// and no Settings resource, so expiration cannot rely on the settings poll.
func (l *activityLog) schedule() {
	if l.closed || l.timer != nil || len(l.rows) == 0 {
		return
	}
	l.timer = time.AfterFunc(time.Until(l.rows[0].At.Add(24*time.Hour)), func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.timer = nil
		l.expire(activityNow(), true)
		l.schedule()
	})
}

func (l *activityLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.timer != nil {
		l.timer.Stop()
	}
	l.rows = nil
}

func (a *App) trimActivity() {
	l := &a.activity
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expire(activityNow(), mcpLog.Get(a.carry(context.Background())))
}

func (a *App) recordMCP(ctx context.Context, tool, operation string, status int, failed bool) {
	actor := model.ActorFrom(ctx)
	var client string
	if actor.Token != nil {
		client, _ = actor.Token.Claims["client_id"].(string)
	}
	a.recordMCPAs(ctx, tool, operation, status, failed, actor.ID, client)
}

func (a *App) recordMCPAs(ctx context.Context, tool, operation string, status int, failed bool, actor, client string) {
	result := "ok"
	switch {
	case status == 401 || status == 403:
		result = "denied"
	case failed || status >= 400:
		result = "failed"
	}
	l := &a.activity
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || !mcpLog.Get(ctx) {
		return
	}
	now := activityNow().UTC()
	l.expire(now, true)
	if len(l.rows) == activityCap {
		l.rows = l.rows[:copy(l.rows, l.rows[1:])]
	}
	l.next++
	l.rows = append(l.rows, MCPEvent{Sequence: l.next, At: now, Request: eventID(model.RequestIDFrom(ctx)), Actor: eventID(actor), Client: eventID(client), Tool: tool, Operation: operation, Status: status, Result: result})
	l.schedule()
}

// MCPReport covers a single process. Next is an exclusive cursor, zero at the end.
type MCPReport struct {
	Enabled  bool       `json:"enabled"`
	Logging  bool       `json:"logging"`
	Instance string     `json:"instance"`
	Events   []MCPEvent `json:"events"`
	Next     uint64     `json:"next,omitempty"`
}

// RecentMCP checks get on the unstored mcp_activity for each page. No default
// permission. A cursor belongs to one instance and must not silently change replicas.
func RecentMCP(ctx context.Context, before uint64) (MCPReport, error) {
	a, _ := ctx.Value(appKey{}).(*App)
	p, ok := PrincipalFrom(ctx)
	if a == nil || !ok || !a.peers["mcp_activity"].Unstored {
		return MCPReport{}, ErrForbidden
	}
	if err := Allowed(ctx, Request{Resource: "mcp_activity", Op: OpGet, Old: map[string]any{"transport": "http"}}, p); err != nil {
		return MCPReport{}, err
	}
	enabled, err := mcpHTTP.Committed(ctx)
	if err != nil {
		return MCPReport{}, err
	}
	l := &a.activity
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.instance == "" {
		l.instance = model.NewID()
	}
	page := MCPReport{Enabled: enabled, Logging: mcpLog.Get(ctx), Instance: l.instance, Events: []MCPEvent{}}
	l.expire(activityNow(), page.Logging)
	for i := len(l.rows) - 1; i >= 0; i-- {
		e := l.rows[i]
		if before != 0 && e.Sequence >= before {
			continue
		}
		if len(page.Events) == 25 {
			page.Next = page.Events[24].Sequence
			break
		}
		page.Events = append(page.Events, e)
	}
	return page, nil
}

type mcpResponse struct {
	http.ResponseWriter
	status int
}

func (w *mcpResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *mcpResponse) WriteHeader(code int) {
	if code >= 200 && w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *mcpResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(b)
}

func pausedMCP(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "MCP over HTTP is paused", http.StatusServiceUnavailable)
}

type mcpCallerKey struct{}

// Keep only the verified actor and client for the fallback HTTP event.
// Unverified requests never set them. The context ends with this request.
type mcpCaller struct{ actor, client string }

func (a *App) mcpHTTPHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mcpPath {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		var called atomic.Bool
		if mcpLog.Get(ctx) {
			out := &mcpResponse{ResponseWriter: w}
			w = out
			caller := &mcpCaller{}
			r = r.WithContext(mcp.WithObserver(context.WithValue(ctx, mcpCallerKey{}, caller), mcp.Observer{Operation: a.mcpOperation, Outcome: func(c context.Context, tool, operation string, status int, failed bool) {
				called.Store(true)
				a.recordMCP(c, tool, operation, status, failed)
			}}))
			defer func() {
				if !called.Load() && (out.status >= 400 || out.status == 0) {
					a.recordMCPAs(ctx, "http", "", out.status, true, caller.actor, caller.client)
				}
			}()
		}
		next.ServeHTTP(w, r)
	})
}

// mcpOperation never records the path itself. A route is named from the
// catalogue, omitting identifiers, queries, fields, files and control input.
func (a *App) mcpOperation(method, path string) string {
	plural, rest, _ := strings.Cut(path, "/")
	switch plural {
	case "":
		return "entry"
	case "batch", "catalogue.json", "openapi.json":
		return plural
	}
	for _, r := range a.peers {
		if r.Plural != plural {
			continue
		}
		if _, suffix, ok := strings.Cut(rest, "/"); ok {
			for _, op := range r.Actions {
				if op.Name == suffix {
					return method + " " + r.Plural + " / " + op.Name
				}
			}
		}
		return method + " " + r.Plural
	}
	return ""
}
