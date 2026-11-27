// Command orders serves one resource, order, from memory, with its OpenAPI
// spec at /openapi.json. Run: go run ./examples/orders
package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/agentum-cloud/z0"
)

func main() {
	addr := flag.String("addr", "localhost:8080", "listen address")
	flag.Parse()

	orders := []z0.Resource{{
		Name:   "order",
		Plural: "orders",
		Fields: []z0.Field{
			{Name: "number", Type: z0.String, Required: true},
			{Name: "total", Type: z0.Int},
			{Name: "paid", Type: z0.Bool},
			{Name: "placed_at", Type: z0.Time},
			{Name: "contact", Type: z0.Email},
			{Name: "phone", Type: z0.Phone},
			{Name: "website", Type: z0.URL},
			{Name: "domain", Type: z0.Domain},
			{Name: "price", Type: z0.Money},
		},
	}}

	api, err := z0.Handler(orders, z0.NewMemoryStore())
	if err != nil {
		log.Fatal(err)
	}
	spec, err := z0.OpenAPI(orders)
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/", api)
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(spec)
	})

	log.Printf("listening on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
