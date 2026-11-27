package z0

import (
	"fmt"
	"regexp"
	"strings"
)

// Option changes what Handler and OpenAPI make.
type Option func(*options)

type options struct {
	basePath string
	explorer bool
}

// WithBasePath says the service is reached under path, such as "/api", when
// something in front of the handler removes it before the request arrives: a
// reverse proxy that strips a prefix. Under http.StripPrefix nothing is needed,
// since the handler reads the prefix from the request. A program that has the path
// in its environment passes it here; the library reads no environment itself.
func WithBasePath(path string) Option { return func(o *options) { o.basePath = path } }

// WithExplorer makes the handler serve a page at /_explorer that reads z0 Hypermedia: it
// draws the links, fields and controls of what it opens and runs a control, so a person can
// see the documents. No resource can have that path, since a plural starts with a letter.
// The page is off unless asked for, since it is one more thing to serve.
func WithExplorer() Option { return func(o *options) { o.explorer = true } }

var basePathForm = regexp.MustCompile(`^(/[A-Za-z0-9._~%!$&'()*+,;=:@-]+)+$`)

// newOptions applies opts; the base path is made to start with / and not end with one.
func newOptions(opts []Option) (options, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.basePath != "" {
		o.basePath = strings.TrimRight(o.basePath, "/")
		if !basePathForm.MatchString(o.basePath) {
			return o, fmt.Errorf("the base path %q must be a path such as /api", o.basePath)
		}
	}
	return o, nil
}
