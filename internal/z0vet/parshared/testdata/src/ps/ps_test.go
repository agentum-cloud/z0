package ps

import (
	"sync"
	"testing"
)

var makers sync.Map
var table = map[string]int{}
var other sync.Map

const shared = "mk:bob"

func TestA(t *testing.T) {
	t.Parallel()
	makers.Store("mk:bob", 1)
	table["k"] = 1
	other.Store("only-a", 1)
}

func TestB(t *testing.T) {
	t.Parallel()
	makers.Store("mk:bob", 2) // want `TestA and TestB both call t.Parallel and write makers under the key "mk:bob"`
	table["k"] = 2            // want `TestA and TestB both call t.Parallel and write table under the key "k"`
	other.Store("only-b", 1)  // another key: fine
}

func TestC(t *testing.T) {
	t.Parallel()
	func() {
		makers.LoadOrStore(shared, 3) // want `TestA and TestC both call t.Parallel and write makers under the key "mk:bob"`
	}()
}

// not parallel: runs alone, in order
func TestSerial(t *testing.T) {
	makers.Store("mk:bob", 4)
}

// a key built at run time is believed to differ
func TestDynamic(t *testing.T) {
	t.Parallel()
	makers.Store(t.Name(), 5)
}

// a variable of the test itself, not of the package
func TestLocal(t *testing.T) {
	t.Parallel()
	var m sync.Map
	m.Store("mk:bob", 6)
	local := map[string]int{}
	local["k"] = 1
}

// the same test twice writes once: not a pair
func TestTwice(t *testing.T) {
	t.Parallel()
	other.Store("twice", 1)
	other.Store("twice", 2)
}
