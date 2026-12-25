// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import "sync/atomic"

// A seam is a value of the code that a test replaces (a limit it shrinks, a function it stands in for) while the goroutines of a server
// another test started still read it: atomic, so that the change is no data race. Set replaces the value, Reset gives back the default.
type seam[T any] struct {
	def T
	v   atomic.Pointer[T]
}

func (s *seam[T]) Get() T {
	if p := s.v.Load(); p != nil {
		return *p
	}
	return s.def
}

func (s *seam[T]) Set(v T) { s.v.Store(&v) }

func (s *seam[T]) Reset() { s.v.Store(nil) }
