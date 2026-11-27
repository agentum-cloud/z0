package z0

// WithExplorer makes the handler serve a page at /_explorer that reads z0 Hypermedia: it
// draws the links, fields and controls of what it opens and runs a control, so a person can
// see the documents. No resource can have that path, since a plural starts with a letter.
// The page is off unless asked for, since it is one more thing to serve.
func WithExplorer() Option { return withPage("GET /_explorer", explorerPage) }
