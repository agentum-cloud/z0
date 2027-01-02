// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"maps"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/engine"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The app's side of the flow driver (internal/flow/driver): every principal and authority a run acts with is built here and handed to the
// driver as the functions of its host, so the driver builds none.

// newFlowEngine is the driver of the runs of an app whose test seams are t; its catalogue is set at assembly.
func newFlowEngine(t *tuning) *driver.Engine {
	return &driver.Engine{Tune: &t.of().Tuning, Host: driver.Host{
		Deliver: deliverTrigger, DatePage: datePage,
		AsFlow: func(ctx context.Context, flowID, via, triggerKey string) context.Context {
			return WithAuthority(ctx, As(Principal{Actor: flowID, Via: via, Kind: KindService, Claims: map[string]any{"trigger_key": triggerKey}}))
		},
		AsCall: func(ctx context.Context, run map[string]any, key, node, row string) context.Context {
			_, auth := runCall(run, key, node, row)
			return WithAuthority(ctx, auth)
		},
		MayCall: func(ctx context.Context, req Request, run map[string]any, key, node string) error {
			p, _ := runCall(run, key, node, "")
			return Allowed(ctx, req, p)
		},
		AnswerSource: flowAnswerSource,
		SerialRead:   postgres.WithSerialRead,
		Snapshot:     postgres.WithSnapshot,
		EachMax:      flowEachMax.Get,
		WaitPoll:     flowWaitPoll.Get,
	}}
}

// flowAnswerSource verifies historical evidence without granting the handler
// or the flow a read of the rules. Only the declaration leaves this view.
func flowAnswerSource(ctx context.Context, id string) (versionlife.Evaluation, error) {
	a, _ := ctx.Value(appKey{}).(*App)
	var source versionlife.Evaluation
	if a == nil {
		return source, errors.New("flow: no app for a decision version")
	}
	err := a.store.View(ctx, func(tx model.Tx) error {
		v, found, err := engine.GetLive(tx, model.ResDecisionVersion, id)
		if found {
			source = fl.AnswerSource(v)
		}
		return err
	})
	return source, err
}

// flowHandler is the one outbox handler of the engine e: a run is driven from the event of its creation.
func flowHandler(e *driver.Engine) Handler {
	return Handler{Name: fl.HandlerName, Match: e.Match, Func: e.Deliver}
}

// runPrincipal is the account of a flow as one of its runs acts: the actor is the flow's id (a rename keeps its grants, a flow made again under
// the name has none), a service and never a person, the run's token kind in its claims, no scopes. Its Via is the chain of the run (principalOf):
// the accounts its starter acted through, then the starter, so a row that reads $actor.via sees every one of them, an agent behind a person
// and the flow behind a flow included; the publisher plays no part.
func runPrincipal(flowID, runID, chain string) Principal {
	return Principal{Actor: flowID, Via: chain, Kind: KindService, Claims: map[string]any{"token_kind": dec.TokenRun, "run_id": runID}}
}

// principalOf is the account the run (its record, or what a start knows of it) acts as: its Via is the whole chain (driver.ChainOf), the accounts its
// starter acted through and the starter.
func principalOf(run map[string]any) Principal {
	return runPrincipal(driver.Str(run, "flow_id"), driver.Str(run, "id"), driver.ChainOf(run))
}

// runCall is the account of run as it makes one call under a key of kind key for the step node (principalOf, whose claims also say the kind of
// key and the step), and the authority of that call: the account, and the guard that makes the write that takes effect ask its run and the step
// row (row, "" before the row is made: no write then) in its own transaction (fl.TokenGuard), put on the context the api of the handler applies.
// [As] keeps no token_kind, and the run's is real (the engine's own), so the authority is built without the strip.
func runCall(run map[string]any, key, node, row string) (Principal, Authority) {
	p := principalOf(run)
	claims := maps.Clone(p.Claims)
	claims["key"], claims["node"] = key, node
	p.Claims = claims
	guard := fl.TokenGuard(driver.Str(run, "id"), key, node, row)
	return p, Authority{func(ctx context.Context) (context.Context, bool) {
		ctx, ok := asPrincipal(model.Unmarked(ctx), p)
		if !ok {
			return nil, false
		}
		return fl.WithTxGuard(ctx, guard), true
	}}
}

// readAsRun reads a record as a client's get shows it to the caller of the hook it is called in (run is nil), or to the account the run acts as:
// masked by the `fields` of the rows, and not found when the rows refuse it. The context is the one z0.Allowed asks in.
// Law: FlowMask.hidden_never_steers_start
func readAsRun(ctx context.Context, resource, id string, run map[string]any) (map[string]any, bool, error) {
	get := model.GetterFrom(ctx)
	if get == nil {
		return nil, false, errors.New("flow: a masked read is asked outside a hook")
	}
	var p Principal
	switch a := model.ActorFrom(ctx); {
	case run != nil:
		p = principalOf(run)
	case a.Anonymous: // a visitor keeps its mark (the zero Principal)
	case a.ID == "": // an actor that is none and no visitor reads nothing
		return nil, false, nil
	default:
		p = principal(a)
	}
	qctx, ok := questionAs(ctx, p) // as z0.Allowed asks, so a question inside a question reads nothing
	if !ok {
		return nil, false, nil
	}
	return get(qctx, resource, id)
}
