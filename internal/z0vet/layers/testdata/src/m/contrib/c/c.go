package c

import (
	_ "m"
	_ "m/contrib/c/sub"
	_ "m/contrib/other"                  // want `module of contrib/ imports only`
	_ "m/internal/model"                 // want `module of contrib/ imports only`
	_ "m/internal/platform"              // the door by which it gives the first rules of its own resources
	_ "m/internal/platform/platformtest" // want `module of contrib/ imports only`
	_ "m/pgtest"                         // want `module of contrib/ imports only`
	_ "m/storagetest"
)
