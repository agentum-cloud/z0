package m

import "testing"

// A trailing marker silences the call on its own line only; a marker alone on its line silences the next line.
//
//testhygiene:serial t.Setenv
func TestTrailingMarkerCoversOneLine(t *testing.T) {
	t.Setenv("M", "1")              //testhygiene:ok the code reads M by design
	t.Setenv("X", "1")              // want `t.Setenv \(1 of 2 in this package\)`
	t.Run("x", func(t *testing.T) { //testhygiene:ok a reason for the line of the closure // want `unused //testhygiene:ok`
		t.Setenv("Y", "1") // want `t.Setenv \(2 of 2 in this package\)`
	})
	//testhygiene:ok the code reads Z by design
	t.Setenv("Z", "1")
}

// A marker that silences nothing is reported, whether it trails code or stands alone.
func TestUnusedMarker(t *testing.T) {
	t.Parallel()
	_ = 1 //testhygiene:ok a stale reason // want `unused //testhygiene:ok`
	//testhygiene:ok another stale reason // want `unused //testhygiene:ok`
	_ = 2
}
