package rest

import "m/internal/memstore" // a test file may import a leaf of a lower layer

var _ = memstore.X
