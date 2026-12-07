package postgres

// the one package that runs a write again
func retryable(code string) bool { return code == "40001" || code == "40P01" }
