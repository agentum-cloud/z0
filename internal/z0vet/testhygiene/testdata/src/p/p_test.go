package p

import "testing"

func TestParallel(t *testing.T) {
	t.Parallel()
}

// A t.Parallel() statement anywhere in the body counts, under any name of the parameter.
func TestParallelLater(tt *testing.T) {
	tt.Helper()
	tt.Parallel()
}

func TestSerial(t *testing.T) { // want `TestSerial runs alone, before every parallel test of the package: call t.Parallel\(\) at its start`
	t.Log("x")
}

func Test(t *testing.T) { // want `Test runs alone`
	t.Log("x")
}

// It reads the process log.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestMarkedSerial(t *testing.T) {
	t.Log("x")
}

// A marker without a reason does not count.
//
//testhygiene:serial
func TestMarkerWithoutReason(t *testing.T) { // want `TestMarkerWithoutReason runs alone`
	t.Log("x")
}

// A t.Parallel of a subtest is not the test's own.
func TestParallelOnlyInASubtest(t *testing.T) { // want `TestParallelOnlyInASubtest runs alone`
	t.Run("sub", func(t *testing.T) {
		t.Parallel()
	})
}

// A test that is parallel needs no marker: one it keeps is reported.
//
//testhygiene:serial a stale reason // want `unused //testhygiene:serial`
func TestMarkedAndParallel(t *testing.T) {
	t.Parallel()
}

//testhygiene:serial a marker on a helper, not on a test // want `unused //testhygiene:serial`
func helper(t *testing.T) { t.Log("x") }

func TestBlank(_ *testing.T) { // want `TestBlank runs alone`
}

// Not tests: go test runs none of them as a test (a TestXxx with another signature does not compile as a test package).
func TestMain(m *testing.M)        { m.Run() }
func Testlower(t *testing.T)       { helper(t) }
func BenchmarkSerial(b *testing.B) { b.Log("x") }
func FuzzSerial(f *testing.F)      { f.Log("x") }
func ExampleSerial()               {}

type suite struct{}

func (suite) TestMethod(t *testing.T) { t.Log("x") }
