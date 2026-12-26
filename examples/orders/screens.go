package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
)

// screens is z0 UI at /app for the people of session (docs/ui.md): z0 draws the lists, the records, the forms and the rules from schemas, and this says what
// they cannot, the name, an icon for each list and the colours of a status.
func screens(schemas []z0.Interface, session z0.Session, more ...ui.Option) (z0.Option, error) {
	u, err := ui.New(schemas, append([]ui.Option{
		ui.WithName("Northwind Orders"),
		ui.WithSession(session),
		ui.WithLogout("/logout"),
		ui.Resource("order", ui.Icon("shopping-cart"), ui.Tones("status", map[string]string{"new": "info", "paid": "success", "cancelled": "danger", "returned": "warning"})),
		ui.Resource("customer", ui.Icon("users")),
		ui.Resource("product", ui.Icon("package")),
	}, more...)...)
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
}
