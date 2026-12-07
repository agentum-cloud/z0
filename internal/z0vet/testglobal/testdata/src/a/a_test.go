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
