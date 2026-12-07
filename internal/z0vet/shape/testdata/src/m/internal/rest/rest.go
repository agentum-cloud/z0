package rest

import (
	"net/http"

	"m/internal/model"
)

type myTx interface{ model.Tx }

type wrap struct{ model.Tx }

type alias = model.Tx

type getter interface {
	Get(string, string) (model.Record, bool, error)
}

func direct(tx model.Tx) { tx.Get("a", "b") }                   // want `reads a record without the scope of the policy`
func list(tx model.Tx)   { tx.List("a", model.Query{}) }        // want `reads a record without the scope of the policy`
func method(tx model.Tx) { _ = tx.List }                        // want `reads a record without the scope of the policy`
func expr(tx model.Tx)   { model.Tx.Get(tx, "a", "b") }         // want `reads a record without the scope of the policy`
func viaAlias(tx alias)  { tx.Get("a", "b") }                   // want `reads a record without the scope of the policy`
func iface(tx myTx)      { tx.Get("a", "b") }                   // want `reads a record without the scope of the policy`
func embed(w wrap)       { w.Get("a", "b") }                    // want `reads a record without the scope of the policy`
func narrow(tx model.Tx) { var g getter = tx; g.Get("a", "b") } // want `reads a record without the scope of the policy`
func assert(tx model.Tx) {
	tx.(interface {
		List(string, model.Query) ([]model.Record, error)
	}).List("a", model.Query{}) // want `reads a record without the scope of the policy`
}

func client(c *http.Client) { c.Get("x") }              // the Get of another type: fine
func insert(tx model.Tx)    { _ = tx.Insert("a", nil) } // another method: fine
func own(g getterOfMine)    { g.Get("a") }              // a Get of another signature: fine

type getterOfMine interface{ Get(string) int }
