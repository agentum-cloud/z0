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

// box has a setter: a test that calls it changes the variable like an assignment.
type box struct{ v int }

func (b *box) Set(x int) { b.v = x }
func (b *box) Get() int  { return b.v }

var plain box
var ptrBox = &box{}

// Plain is changed through its setter by the external test package.
var Plain box // want Plain:`readByCode`

// tun is like a seam: its only plain field is set in its literal, the rest is atomic.
type tun struct {
	def int
	n   atomic.Int64
}

func (t *tun) Set(d int) { t.n.Store(int64(d)) }
func (t *tun) Get() int {
	if n := t.n.Load(); n != 0 {
		return int(n)
	}
	return t.def
}

var safeStruct = tun{def: 1}
var safeWhole = tun{def: 1}
var holder struct{ n atomic.Int64 }

func init() {
	_, _, _, _, _, _ = plain.Get(), ptrBox.Get(), Plain.Get(), safeStruct.Get(), safeWhole.Get(), holder.n.Load()
}

// holderPtr is a pointer: a setter of what it points to does not change the variable.
var holderPtr = &struct{ b box }{}

func init() { _ = holderPtr.b.Get() }
