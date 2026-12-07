package a_test

import (
	"testing"

	"a"
)

func TestFromOutside(t *testing.T) {
	a.Exported = func() {} // want `Exported is assigned by a test and read by code of its package`
	a.Safe.Store(true)
}
