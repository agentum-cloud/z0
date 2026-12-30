// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// This file lifts the step-up challenge of a hop to the answer of /mcp (MCP authorization, "runtime insufficient scope"). The SDK has
// no 403 for one tool call, so the call becomes a JSON-RPC error and the HTTP server of /mcp gives that answer the status and the header.

// rpcInsufficientScope is the JSON-RPC code of a tool call refused for the scopes of the token: in the server range, below the codes
// the MCP specification reserves, and none of the SDK's (which holds -32001 to -32005: -32003 is its "client is closing", and its
// client reads it so). The data of the error is what the tool result would have held: the status and the problem.
const rpcInsufficientScope = -32010

// StepUp holds a WWW-Authenticate value: the challenge of a 403 insufficient_scope, "" while there is none.
type StepUp struct {
	v         atomic.Value
	status    atomic.Int32
	operation string
}

type observerKey struct{}

// Observer names the route from known operations only. Each tool has its own
// last hop even when a batch is served concurrently.
type Observer struct {
	Operation func(method, path string) string
	Outcome   func(context.Context, string, string, int, bool)
}

// WithObserver reports one outcome per HTTP tool call. No arguments or results leave the server.
func WithObserver(ctx context.Context, report Observer) context.Context {
	return context.WithValue(ctx, observerKey{}, report)
}

// Challenge is the value held.
func (s *StepUp) Challenge() string { c, _ := s.v.Load().(string); return c }

type (
	stepUpKey struct{} // the *StepUp of one request of /mcp
	hopKey    struct{} // the *StepUp of one tool call: what its last hop answered
)

// WithStepUp is ctx for a request of /mcp whose server can answer 403: after a tool call whose last hop was refused for scopes, the
// StepUp holds the challenge, and the call is answered as a JSON-RPC error. Without it (stdio) the call keeps its tool result.
func WithStepUp(ctx context.Context) (context.Context, *StepUp) {
	s := &StepUp{}
	return context.WithValue(ctx, stepUpKey{}, s), s
}

// hop notes the challenge of a hop of the tool call of ctx, "" when its answer is no scope refusal: only the last hop counts.
func hop(ctx context.Context, status int, challenge string) {
	if s, ok := ctx.Value(hopKey{}).(*StepUp); ok {
		s.status.Store(int32(status))
		if status != 403 || !strings.HasPrefix(challenge, `Bearer error="insufficient_scope"`) {
			challenge = ""
		}
		s.v.Store(challenge)
	}
}

func stepUp(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		out, ok := ctx.Value(stepUpKey{}).(*StepUp)
		if !ok || method != "tools/call" {
			return next(ctx, method, req)
		}
		last := &StepUp{} // its own: the calls of a JSON-RPC batch run side by side
		res, err := next(context.WithValue(ctx, hopKey{}, last), method, req)
		tr, _ := res.(*mcp.CallToolResult)
		if observe, ok := ctx.Value(observerKey{}).(Observer); ok {
			tool := "unknown"
			if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params != nil && (params.Name == "open" || params.Name == "run") {
				tool = params.Name
			}
			observe.Outcome(ctx, tool, last.operation, int(last.status.Load()), err != nil || tr == nil || tr.IsError)
		}
		if err != nil || tr == nil || len(tr.Content) != 1 || last.Challenge() == "" {
			return res, err
		}
		text, ok := tr.Content[0].(*mcp.TextContent)
		if !ok {
			return res, err
		}
		out.v.Store(last.Challenge())
		return nil, &jsonrpc.Error{Code: rpcInsufficientScope, Message: "insufficient_scope", Data: json.RawMessage(text.Text)}
	}
}
