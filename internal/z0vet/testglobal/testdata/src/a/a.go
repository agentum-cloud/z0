package a

import (
	"sync"
	"sync/atomic"
)

var tap func()                    // assigned by a test and read here: flagged
var atomicTap atomic.Pointer[int] // atomic: a test uses its methods, never assigns it
var counter atomic.Int64

var mu sync.Mutex

// guarded by mu
var guarded int

// guarded by nobody
var badGuard int // the comment names no mutex of the package

var viaAddr int
var viaIndex = map[string]int{}
var viaField struct{ n int }
var viaInc int
var viaOp int
var viaParen int

var serialOK int       // testglobal:serial read only on the goroutine of the test that sets it
var serialNoReason int // testglobal:serial

var onlyTest int // assigned by tests, read by no code: fine
var onlyCode int // read here, assigned by no test: fine
var initOnly int // assigned in an init function of a test: runs before any test
var mainOnly int // assigned in TestMain: runs before any test

// Exported is assigned by the external test package.
var Exported func() // want Exported:`readByCode`

// Safe is assigned by the external test package, but it is atomic.
var Safe atomic.Bool

// Run reads every variable.
func Run() {
	if tap != nil {
		tap()
	}
	_ = atomicTap.Load()
	_ = counter.Load()
	mu.Lock()
	_ = guarded
	mu.Unlock()
	_, _, _, _, _, _ = badGuard, viaAddr, viaIndex, viaField, viaInc, viaOp
	_, _, _, _, _ = viaParen, onlyCode, initOnly, mainOnly, Safe.Load()
	_, _ = serialOK, serialNoReason
	if Exported != nil {
		Exported()
	}
}
