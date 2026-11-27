package z0

// The Currency type: an ISO 4217 code in capitals, one of those in currencyList
// (see currency_table.go, made from the list that SIX publishes). The currency
// of a Money is the same type, so both are checked against the same table.

var currencyDigits = func() map[string]int {
	m := make(map[string]int, len(currencyList))
	for _, c := range currencyList {
		m[c.Code] = c.Digits
	}
	return m
}()

func validCurrency(s string) bool {
	_, ok := currencyDigits[s]
	return ok
}

// MinorDigits is the number of digits after the decimal point of a currency in
// its smallest unit: 2 for USD, 0 for VND and JPY, 3 for KWD, 4 for CLF. It
// turns an amount in minor units (what a Money holds) into the amount people
// read. ok is false for a code that is not a Currency.
func MinorDigits(code string) (digits int, ok bool) {
	digits, ok = currencyDigits[code]
	return
}

// currencySchema is the JSON schema of a currency code: the codes of the table,
// so a client, a form and an MCP tool can list them.
func currencySchema() map[string]any {
	codes := make([]string, len(currencyList))
	for i, c := range currencyList {
		codes[i] = c.Code
	}
	return map[string]any{
		"type":        "string",
		"description": "an ISO 4217 currency code, from the list SIX published on " + currencyListPublished,
		"enum":        codes,
	}
}
