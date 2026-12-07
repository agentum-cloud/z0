package retry // want `the retry exception "retry/retry.go: stale" matches nothing`

const code = "40001" // want `holds the SQLSTATE of a retry`

func literal(s string) bool { return s == "40P01" } // want `holds the SQLSTATE of a retry`

func named() string { return code } // want `holds the SQLSTATE of a retry`

func other() string { return "23505" } // not a code of a retry

// allowed is in the table
func allowed() string { return "40001" }
