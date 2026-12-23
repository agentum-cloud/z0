package k

import (
	"context"

	"m"
)

func testWrite(rec map[string]any) { rec["not_before"] = m.At(context.Background()) } // a test file is not read
