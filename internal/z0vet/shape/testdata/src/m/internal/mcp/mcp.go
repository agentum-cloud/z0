package mcp

import "m/internal/model"

func read(tx model.Tx) { tx.List("a", model.Query{}) } // want `reads a record without the scope of the policy`
