package rest

import "m/internal/model"

// a test file reads with the transaction to set a table up: not looked at
func setup(tx model.Tx) { tx.Get("a", "b") }
