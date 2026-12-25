// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package theme

import "slices"

// Merge returns the effective tokens of both modes. For each token of each mode the value is the first found in: the stored theme's
// mode, the stored theme's shared tokens, the application's mode, the application's shared tokens, the default's mode, the default's
// shared tokens. A value never crosses from one mode to the other. Keys outside the closed set are dropped. The result shares no map
// with its arguments.
func Merge(stored, app, def Theme) Resolved {
	return Resolved{Light: mergeMode(Light, stored, app, def), Dark: mergeMode(Dark, stored, app, def)}
}

func mergeMode(m Mode, stored, app, def Theme) Tokens {
	out := Tokens{}
	// the layers from the last to the first, so that the first to hold a key writes it last
	for _, layer := range []Tokens{def.Shared, def.Of(m), app.Shared, app.Of(m), stored.Shared, stored.Of(m)} {
		for k, v := range layer {
			if _, shared := sharedKinds[k]; shared || slices.Contains(colourKeys, k) {
				out[k] = v
			}
		}
	}
	return out
}
