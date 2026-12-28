package c

import (
	_ "m/contrib/other"                  // a test may assemble an app with another module
	_ "m/internal/platform/platformtest" // a test may put rules in force
	_ "m/internal/rest"                  // want `module of contrib/ imports only`
	_ "m/pgtest"                         // a test may make its scratch database
)
