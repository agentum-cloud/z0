package m

import "context"

func probe(a authConfig) { _, _ = a.verify(context.Background(), "t") } // a test file is not read
