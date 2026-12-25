package sub

import "m/internal/model"

// a package below a guarded one is guarded too
func read(tx model.Tx) { tx.Get("a", "b") } // want `reads a record without the scope of the policy`
