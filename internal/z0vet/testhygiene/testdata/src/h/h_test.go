package h

import (
	"os"
	"testing"
	"time"
)

const pause = 3 * time.Second

//testhygiene:serial t.Setenv
func TestEnv(t *testing.T) {
	t.Setenv("A", "1") // want `t.Setenv \(1 of 3 in this package\)`
	os.Setenv("B", "2")
}

//testhygiene:serial t.Setenv
func TestEnvAgain(t *testing.T) {
	t.Setenv("A", "2") // want `t.Setenv \(2 of 3 in this package\)`
	t.Run("sub", func(t *testing.T) {
		t.Setenv("A", "3") // want `t.Setenv \(3 of 3 in this package\)`
	})
}

//testhygiene:serial t.Setenv
func TestMarked(t *testing.T) {
	t.Setenv("M", "1") //testhygiene:ok the code reads M by design
	//testhygiene:ok the code reads M by design
	t.Setenv("M", "2")
	time.Sleep(time.Second) //testhygiene:ok a wall-clock wait by design
}

func BenchmarkEnv(b *testing.B) {
	var tb testing.TB = b
	_ = tb
}

func TestSleeps(t *testing.T) {
	t.Parallel()
	time.Sleep(time.Second)                                // want `time.Sleep\(1s\) in a test`
	time.Sleep(pause)                                      // want `time.Sleep\(3s\) in a test`
	time.Sleep(1500 * time.Millisecond)                    // want `time.Sleep\(1.5s\) in a test`
	time.Sleep(999 * time.Millisecond)                     // short: fine
	time.Sleep(time.Duration(len(t.Name())) * time.Second) // not a constant: not looked at
	d := 2 * time.Second
	time.Sleep(d)
}
