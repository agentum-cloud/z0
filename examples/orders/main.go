// Command orders serves one resource, order, with its OpenAPI spec at
// /openapi.json. It keeps the records in memory, or in PostgreSQL with -db.
// Run: go run ./examples/orders [-db postgres://user:pass@host:port/dbname]
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	addr := flag.String("addr", "localhost:8080", "listen address")
	db := flag.String("db", "", "PostgreSQL URL; empty keeps the records in memory")
	ddl := flag.Bool("ddl", false, "print the CREATE TABLE statements and exit; z0 never runs them")
	flag.Parse()

	orders := []z0.Resource{{
		Name:   "order",
		Plural: "orders",
		Fields: []z0.Field{
			{Name: "number", Type: z0.String, Filter: true, Unique: true},
			{Name: "status", Type: z0.String, Optional: true, Filter: true, Enum: []string{"new", "paid", "shipped"}, Default: "new"},
			{Name: "total", Type: z0.Int, Optional: true, Filter: true, Min: new(int64(0))},
			{Name: "paid", Type: z0.Bool, Optional: true, Filter: true},
			{Name: "placed_at", Type: z0.Time, Optional: true, Filter: true},
			{Name: "contact", Type: z0.Email, Optional: true},
			{Name: "phone", Type: z0.Phone, Optional: true},
			{Name: "website", Type: z0.URL, Optional: true},
			{Name: "domain", Type: z0.Domain, Optional: true},
		},
	}}

	if *ddl {
		sql, err := z0.SQL(orders)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(sql)
		return
	}

	store := z0.NewMemoryStore(orders...)
	if *db != "" {
		store = openPostgres(*db, orders)
	}
	base := z0.WithBasePath(os.Getenv("Z0_BASE_PATH"))             // "" at the root; "/api" behind a proxy that strips /api
	api, err := z0.Handler(orders, store, base, z0.WithExplorer()) // the explorer is at /_explorer
	if err != nil {
		log.Fatal(err)
	}
	spec, err := z0.OpenAPI(orders, base)
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/", api)
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(spec)
	})

	log.Printf("listening on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

// openPostgres connects and, when the first table is missing, creates the tables.
// ponytail: a database that already has the table is used as it is, with no
// check that it matches orders; a migration tool does that.
func openPostgres(url string, rs []z0.Resource) z0.Store {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", rs[0].Plural).Scan(&exists); err != nil {
		log.Fatal(err)
	}
	if !exists {
		ddl, err := z0.SQL(rs)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := pool.Exec(ctx, ddl); err != nil {
			log.Fatal(err)
		}
		log.Print("created the tables")
	}
	s, err := postgres.New(pool, rs)
	if err != nil {
		log.Fatal(err)
	}
	return s
}
