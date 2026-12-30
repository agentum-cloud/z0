// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"fmt"
	"strings"

	"github.com/agentum-cloud/z0/internal/condition"
)

type inputEdge struct {
	to int
	at string
}

// checkInputOrder checks new versions only. Stored versions still bind their inputs in
// the order in which they were saved. Never sort the declarations to make a table pass.
// Law: Cond3.input_complete
func checkInputOrder(f *faults, inputs []condition.Input) {
	names := make(map[string]int, len(inputs))
	for i, in := range inputs {
		names[in.Name] = i
	}
	edges := make([][]inputEdge, len(inputs))
	for i := range inputs {
		inputs[i].Value.Reads(fmt.Sprintf("/inputs/%d/value", i), func(site condition.ReadSite) {
			if name, ok := strings.CutPrefix(site.Name, "$input."); ok {
				if to, found := names[name]; found {
					edges[i] = append(edges[i], inputEdge{to, site.Pointer})
				}
			}
		})
	}
	component := inputComponents(edges)
	for i, uses := range edges {
		for _, use := range uses {
			switch {
			case component[i] == component[use.to]:
				f.add(use.at, "input_cycle", "input %q depends on itself through %q", inputs[i].Name, inputs[use.to].Name)
			case i < use.to:
				f.add(use.at, "input_forward_reference", "declare input %q before %q", inputs[use.to].Name, inputs[i].Name)
			}
		}
	}
}

// inputComponents assigns each strongly connected component its root's discovery number
// (Tarjan). An edge lies on a cycle exactly when both ends have the same component.
func inputComponents(edges [][]inputEdge) []int {
	number, low, component := make([]int, len(edges)), make([]int, len(edges)), make([]int, len(edges))
	var stack []int
	next := 0
	var visit func(int)
	visit = func(i int) {
		next++
		number[i], low[i] = next, next
		stack = append(stack, i)
		for _, e := range edges[i] {
			j := e.to
			if number[j] == 0 {
				visit(j)
				low[i] = min(low[i], low[j])
			} else if component[j] == 0 {
				low[i] = min(low[i], number[j])
			}
		}
		if low[i] != number[i] {
			return
		}
		for {
			j := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			component[j] = number[i]
			if j == i {
				return
			}
		}
	}
	for i := range edges {
		if number[i] == 0 {
			visit(i)
		}
	}
	return component
}
