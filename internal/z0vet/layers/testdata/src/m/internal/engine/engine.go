package engine

import "m/internal/memstore" // want `package internal/engine imports internal/memstore, a leaf: only the root package may import it` `package internal/engine \(layer 1\) imports internal/memstore \(layer 2\)`

var _ = memstore.X
