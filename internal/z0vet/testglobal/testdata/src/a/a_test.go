package a

import (
	"os"
	"testing"
)

func init() { initOnly = 1 }

func TestMain(m *testing.M) {
	mainOnly = 1
	os.Exit(m.Run())
}

func TestSeams(t *testing.T) {
	tap = func() {}           // want `tap is assigned by a test and read by code of its package.*belongs to the app.*only stops the race`
	atomicTap.Store(new(int)) // atomic: not an assignment of the variable
	counter.Add(1)
	guarded = 1   // guarded by mu
	badGuard = 1  // want `badGuard is assigned by a test and read by code`
	p := &viaAddr // want `viaAddr is assigned by a test and read by code`
	_ = p
	viaIndex["k"] = 1 // want `viaIndex is assigned by a test and read by code`
	viaField.n = 1    // want `viaField is assigned by a test and read by code`
	viaInc++          // want `viaInc is assigned by a test and read by code`
	viaOp += 2        // want `viaOp is assigned by a test and read by code`
	(viaParen) = 3    // want `viaParen is assigned by a test and read by code`
	onlyTest = 1
	serialOK = 1
	serialNoReason = 1 // want `serialNoReason is assigned by a test and read by code`
	local := tap       // a read of the variable by a test is not a change
	_ = local
	t.Cleanup(func() {
		tap = nil // want `tap is assigned by a test and read by code of its package`
	})
}

// The variables below are declared here because analysistest drops a diagnostic that the pass with the test files reports in a non-test
// file; under go vet the pass reports it where the variable is declared, in either.

var serialUnused int // testglobal:serial no test changes it // want `serialUnused carries a marker`

// guarded by mu
var guardedUnused int // want `guardedUnused carries a marker`

// ExportedMarked may be changed by a test of another package: not reported.
//
// testglobal:serial an external test sets it
var ExportedMarked int

func TestSetters(t *testing.T) {
	plain.Set(2) // want `plain is assigned by a test and read by code`
	ptrBox.Set(1)
	safeStruct.Set(3)
	safeWhole = tun{def: 2} // want `safeWhole is assigned by a test and read by code`
	holder.n.Add(1)
	mu.Lock()
	mu.Unlock()
}

func TestSetterThroughAPointer(t *testing.T) {
	holderPtr.b.Set(1)
}
