package w // want `the exception "w/w.go: gone: users" matches nothing`

const (
	insertUser = `INSERT INTO users (id) VALUES ($1)` // want `writes users, the table of a declared resource of identity`
	base       = "UPDATE public.api_keys SET x = 1"   // want `writes api_keys`
	whole      = base + " WHERE id = $1"              // want `writes api_keys`
	selectOnly = `SELECT * FROM users`
	private    = `INSERT INTO identity.token (id) VALUES ($1)`
	other      = `DELETE FROM plain WHERE id = $1`
	upsert     = `INSERT INTO identity.otp (id) VALUES ($1) ON CONFLICT (id) DO UPDATE SET id = $1`
	lock       = `SELECT id FROM users FOR UPDATE`
	prefixed   = `UPDATE users_archive SET x = 1`
)

func use(exec func(string, ...any)) {
	exec(insertUser)                                                                                                                             // the use of a constant: reported where it is declared
	exec(`WITH u AS (INSERT INTO "oauth_clients" (id) VALUES ($1) RETURNING id) DELETE FROM oauth_grants WHERE client_id IN (SELECT id FROM u)`) // want `writes oauth_clients` `writes oauth_grants`
	exec(`insert into SIGNING_KEYS (id) values ($1)`)                                                                                            // want `writes signing_keys`
}

// allowed is named in the table, for users only
func allowed(exec func(string, ...any)) {
	exec(`UPDATE users SET x = 1`)
	exec(`UPDATE users SET y = 1`)
}

func partly(exec func(string, ...any)) {
	exec(`UPDATE settings SET x = 1; UPDATE flows SET y = 1`) // want `writes flows, the table of a declared resource of core`
}

func nested(exec func(string, ...any)) {
	func() {
		exec(`DELETE FROM decisions WHERE id = $1`) // want `writes decisions`
	}()
}

type row struct{}

func (row) Scan(...any) {}

func chained(query func(string, ...any) row) {
	query(`WITH o AS (SELECT 1) UPDATE api_keys SET x = 1 RETURNING 1`).Scan() // want `writes api_keys`
}
