package explorer

import "m/internal/model"

func read(tx model.Tx) { tx.Get("a", "b") } // want `reads a record without the scope of the policy`
