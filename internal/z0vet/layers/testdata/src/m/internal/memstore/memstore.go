package memstore

import "m/internal/storetest" // want `package internal/memstore \(layer 2\) imports internal/storetest \(layer 4\)`

var X = storetest.X
