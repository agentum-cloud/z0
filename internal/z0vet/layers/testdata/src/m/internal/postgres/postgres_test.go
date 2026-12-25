package postgres

import "m/internal/migrate" // listed in testMay: the tests of postgres make their tables with the DDL

var _ = migrate.X
