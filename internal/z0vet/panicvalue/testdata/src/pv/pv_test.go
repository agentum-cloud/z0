package pv

import (
	"fmt"
	"testing"
)

// A test may print what it recovered: it is not code of the library.
func TestPrints(t *testing.T) {
	defer func() { t.Log(fmt.Sprint(recover())) }()
	panic("x")
}
