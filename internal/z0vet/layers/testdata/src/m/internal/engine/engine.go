package engine

import "m/internal/postgres" // want `package internal/engine imports internal/postgres, a leaf: only the root package may import it` `package internal/engine \(layer 1\) imports internal/postgres \(layer 2\)`

var _ = postgres.X
