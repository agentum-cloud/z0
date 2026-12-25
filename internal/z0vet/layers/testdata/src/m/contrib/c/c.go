package c

import (
	_ "m"
	_ "m/contrib/c/sub"
	_ "m/contrib/other"  // want `module of contrib/ imports only`
	_ "m/internal/model" // want `module of contrib/ imports only`
	_ "m/lifecycle"
	_ "m/pgtest" // want `module of contrib/ imports only`
	_ "m/storagetest"
)
