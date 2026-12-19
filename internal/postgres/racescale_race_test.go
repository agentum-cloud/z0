// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build race

package postgres_test

// raceScale is 5 under the race detector: it costs 2 to 20 times the CPU, and the nightly runs every package under it, where a budget of 2 s
// took 4.6 s (2026-12-19). A budget scaled by it stays under what it tells apart: each use says what that is.
const raceScale = 5
