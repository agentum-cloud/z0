package identity

import (
	_ "m/contrib/mail"  // the one pair of modules that may
	_ "m/contrib/other" // want `module of contrib/ imports only`
)
