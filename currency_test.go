package z0

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// The table is made by a program from a published list; these tests do not read
// the list, they hold the table to what must be true of any list of currencies.
func TestCurrencyTable(t *testing.T) {
	if len(currencyList) < 150 {
		t.Fatalf("%d currencies, a table of ISO 4217 has about 165", len(currencyList))
	}
	codes := make([]string, len(currencyList))
	for i, c := range currencyList {
		codes[i] = c.Code
		if len(c.Code) != 3 || strings.ToUpper(c.Code) != c.Code || c.Digits < 0 || c.Digits > 4 || c.Name == "" {
			t.Errorf("a row that is not ISO 4217: %+v", c)
		}
	}
	if !sort.StringsAreSorted(codes) {
		t.Error("the table is not sorted by code")
	}
	for i := 1; i < len(codes); i++ {
		if codes[i] == codes[i-1] {
			t.Errorf("%s twice", codes[i])
		}
	}
	if len(currencyDigits) != len(currencyList) {
		t.Errorf("the map has %d codes, the list %d", len(currencyDigits), len(currencyList))
	}
}

func TestMinorDigits(t *testing.T) {
	for code, want := range map[string]int{
		"USD": 2, "EUR": 2, "VND": 0, "JPY": 0, "KRW": 0, "KWD": 3, "BHD": 3, "CLF": 4, "UYW": 4,
		"VES": 2, "SLE": 2, "ZWG": 2, // codes that x/text/currency does not know
	} {
		if got, ok := MinorDigits(code); !ok || got != want {
			t.Errorf("MinorDigits(%s) = %d, %v; want %d", code, got, ok, want)
		}
	}
	for _, code := range []string{
		"HRK",                             // withdrawn when Croatia took the euro
		"XXX", "XAU", "XAG", "XTS", "XDR", // no minor unit: no currency, metals, the test code, the SDR
		"BTC", "usd", "Usd", "US", "USDD", "", " USD", "US$",
	} {
		if d, ok := MinorDigits(code); ok {
			t.Errorf("MinorDigits(%q) = %d, true; it is not a Currency", code, d)
		}
	}
}

func TestCurrencyField(t *testing.T) {
	h := newServer(t)
	for code, want := range map[string]int{
		"EUR": 201, "VND": 201, "KWD": 201, "VES": 201,
		"usd": 400, "HRK": 400, "XXX": 400, "XAU": 400, "BTC": 400, "US": 400, "": 400, " EUR": 400,
	} {
		w := do(h, "POST", "/orders", `{"number":"A","invoice_currency":"`+code+`"}`)
		if w.Code != want {
			t.Errorf("invoice_currency %q: want %d, got %d %s", code, want, w.Code, w.Body)
		}
	}
	if w := do(h, "POST", "/orders", `{"number":"A","invoice_currency":3}`); w.Code != 400 {
		t.Errorf("a number for a currency: %d", w.Code)
	}
	// a currency can be filtered by, like any one-column type
	do(h, "POST", "/orders", `{"number":"B","invoice_currency":"JPY"}`)
	var p page
	json.Unmarshal(do(h, "GET", "/orders?invoice_currency=JPY", "").Body.Bytes(), &p)
	if len(p.Items) != 1 || p.Items[0]["number"] != "B" {
		t.Errorf("filter by currency: %v", p.Items)
	}
	if w := do(h, "GET", "/orders?invoice_currency=jpy", ""); w.Code != 400 {
		t.Errorf("a filter with a lower-case code: %d", w.Code)
	}
}

// TestMoneyUsesTheCurrencyTable: the currency of a Money is a Currency.
func TestMoneyUsesTheCurrencyTable(t *testing.T) {
	h := newServer(t)
	for code, want := range map[string]int{"USD": 201, "VES": 201, "ZWG": 201, "HRK": 400, "XXX": 400, "XAU": 400, "usd": 400, "US": 400} {
		w := do(h, "POST", "/orders", `{"number":"A","price":{"amount":1,"currency":"`+code+`"}}`)
		if w.Code != want {
			t.Errorf("Money in %q: want %d, got %d %s", code, want, w.Code, w.Body)
		}
	}
}

func TestSpecListsTheCurrencies(t *testing.T) {
	raw, _ := OpenAPI([]Resource{order})
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	var field struct {
		Type, Description string
		Enum              []string
	}
	json.Unmarshal(spec.Components.Schemas["order"].Properties["invoice_currency"], &field)
	if field.Type != "string" || len(field.Enum) != len(currencyList) || !strings.Contains(field.Description, currencyListPublished) {
		t.Errorf("the schema of a Currency: %+v", field)
	}
	for _, code := range []string{"USD", "VES"} {
		found := false
		for _, e := range field.Enum {
			found = found || e == code
		}
		if !found {
			t.Errorf("%s is not in the enum", code)
		}
	}
	// the currency inside a Money lists the same codes
	var money struct {
		Properties struct{ Currency struct{ Enum []string } }
	}
	json.Unmarshal(spec.Components.Schemas["order"].Properties["price"], &money)
	if len(money.Properties.Currency.Enum) != len(currencyList) {
		t.Errorf("the currency of a Money lists %d codes", len(money.Properties.Currency.Enum))
	}
}

// TestSQLOfACurrency: three capital letters in a column of that width.
func TestSQLOfACurrency(t *testing.T) {
	ddl, err := SQL([]Resource{order})
	if err != nil || !strings.Contains(ddl, `"invoice_currency" char(3)`) {
		t.Errorf("DDL of a currency: %v\n%s", err, ddl)
	}
}
