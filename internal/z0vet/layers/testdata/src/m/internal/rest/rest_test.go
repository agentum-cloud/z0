package rest

import "m/internal/postgres" // a test file may import a leaf of a lower layer

var _ = postgres.X
