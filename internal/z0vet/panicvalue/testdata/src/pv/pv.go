package pv

import (
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"reflect"
)

var last string

type box struct{ v any }

func sink(any) {}

func viaType() (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panicked (%T)", p) // the type: fine
			slog.Error("panicked", "panic_type", fmt.Sprintf("%T", p))
			log.Printf("panic %T: fixed text", p)
			_ = reflect.TypeOf(p)
		}
	}()
	return nil
}

func value() (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panicked: %v", p) // want `the value of recover\(\) is formatted with %v`
			slog.Error("panicked", "panic", p)  // want `the value of recover\(\) reaches slog.Error`
			log.Println("panic", p)             // want `the value of recover\(\) reaches log.Println`
			last = fmt.Sprint(p)                // want `the value of recover\(\) reaches fmt.Sprint`
			sink(p)                             // want `the value of recover\(\) reaches sink`
			_ = box{v: p}                       // want `the value of recover\(\) is stored in a composite literal`
		}
	}()
	return nil
}

func moreVerbs() {
	defer func() {
		p := recover()
		_ = fmt.Sprintf("%d %T", 1, p)     // the second verb is %T: fine
		_ = fmt.Sprintf("%T %v", p, p)     // want `the value of recover\(\) is formatted with %v`
		_ = fmt.Sprintf("%*d %T", 3, 4, p) // fine: the star takes an argument
		_ = fmt.Sprintf("%[1]v", p)        // want `the value of recover\(\) is formatted with an explicit index`
		f := "%T"
		_ = fmt.Sprintf(f, p) // want `the value of recover\(\) is formatted with a format that is not a constant`
		_ = fmt.Sprintf("%%v %T", p)
		fmt.Println(recover()) // want `the value of recover\(\) reaches fmt.Println`
	}()
}

func fieldAndReturn() any {
	var b box
	defer func() {
		p := recover()
		b.v = p // want `the value of recover\(\) is stored in an assignment to something other than a variable`
	}()
	defer func() {
		if p := recover(); p != nil {
			sink(p.(error).Error()) // want `the value of recover\(\) reaches Error`
		}
	}()
	return b
}

func returned() any {
	p := recover()
	return p // want `the value of recover\(\) is returned`
}

func alias() {
	defer func() {
		p := recover()
		q := p
		r := (q)
		sink(r) // want `the value of recover\(\) reaches sink`
	}()
}

func assertion() {
	defer func() {
		if p := recover(); p != nil {
			if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(p) // a re-panic: fine
			}
			if err, ok := p.(error); ok {
				sink(err) // want `the value of recover\(\) reaches sink`
			}
			switch v := p.(type) {
			case string:
				sink(v) // want `the value of recover\(\) reaches sink`
			case int:
				_ = v == 1
			}
			var s fmt.Stringer
			_, _ = p.(fmt.Stringer)
			_ = s
		}
	}()
}

func untouched() {
	defer func() {
		if recover() != nil { // only the fact of a panic: fine
			sink("a panic")
		}
	}()
	defer func() {
		_ = recover() // dropped: fine
	}()
	defer func() {
		_ = fmt.Sprint(someOther()) // not a recovered value: fine
	}()
}

func someOther() any { return 1 }

var lastPanic any

// The value assigned to a variable the caller reads after the deferred function ends reaches whoever logs it.
func intoNamedResult() (err error) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(error); ok {
				err = e // want `the value of recover\(\) is stored in err, which outlives the function that recovered it`
			}
		}
	}()
	return nil
}

func intoNamedResultDirect() (v any) {
	defer func() { v = recover() }() // want `the value of recover\(\) is stored in v, which outlives the function that recovered it`
	return nil
}

func intoPackageVar() {
	defer func() { lastPanic = recover() }() // want `the value of recover\(\) is stored in lastPanic, which outlives the function that recovered it`
}

func intoOuterLocal() {
	var rec any
	defer func() {
		p := recover()
		rec = p // want `the value of recover\(\) is stored in rec, which outlives the function that recovered it`
	}()
	_ = rec
}

func intoOwnLocal() {
	defer func() {
		var q any // declared inside: fine (its own uses are judged)
		q = recover()
		_ = q != nil
	}()
}
