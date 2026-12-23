package postgres_test

import "m" // want `package internal/postgres \(layer 2\) imports \. \(layer 5\)`

var _ = m.X
