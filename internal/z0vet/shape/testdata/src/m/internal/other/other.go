package other

import "m/internal/model"

// not one of the guarded packages: the engine and the stores read with the transaction
func read(tx model.Tx) { tx.Get("a", "b") }
