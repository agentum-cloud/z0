// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// A condition reads a named input through the public parser, check and bind: a closed one folds.
func TestParseInputs(t *testing.T) {
	in, err := z0.ParseInputs([]byte(`[{"name":"two","value":{"+":[1,1]}}]`))
	if err != nil {
		t.Fatal(err)
	}
	c, err := z0.ParseCondition([]byte(`{"field":"$input.two","eq":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Check(z0.Decl{}, z0.ModeScope, in...); err != nil {
		t.Fatal(err)
	}
	f, err := c.Bind(z0.Env{At: time.Now(), Mode: z0.ModeScope, Inputs: in})
	if err != nil || !reflect.DeepEqual(f, z0.All()) {
		t.Fatalf("%+v %v", f, err)
	}
}
