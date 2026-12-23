package rest

import (
	"m/internal/explorer" // want `package internal/rest \(layer 3\) imports internal/explorer \(layer 3\)`
	"m/internal/postgres" // want `package internal/rest imports internal/postgres, a leaf: only the root package may import it`
)

var X = explorer.X + postgres.X
