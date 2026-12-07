package a_test

import (
	"testing"

	"a"
)

func TestFromOutside(t *testing.T) {
	a.Exported = func() {} // want `Exported is assigned by a test and read by code of its package`
	a.Safe.Store(true)
}

func TestSetterFromOutside(t *testing.T) {
	a.Plain.Set(1) // want `Plain is assigned by a test and read by code of its package`
}
