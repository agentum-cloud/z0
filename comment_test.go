// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

type commentFault struct{ Schema }

var commentText string // resources makes its own value of the type, so the text comes from here

func (commentFault) Fields() []Field { return []Field{String("title").Comment(commentText)} }

//testhygiene:serial writes commentText, package state other tests share
func TestACommentIsOneTo500Characters(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"", "the Comment is empty"}, {" \t\n", "the Comment is empty"},
		{strings.Repeat("é", 501), "the Comment has 501 characters, at most 500"},
		{"fine", ""}, {strings.Repeat("é", 500), ""}, // 500 characters are 1,000 bytes
	} {
		commentText = tc.text
		rs, err := resources([]Interface{commentFault{}})
		switch {
		case tc.want == "" && (err != nil || rs[0].Fields[0].Comment != tc.text):
			t.Errorf("%.20q: %v", tc.text, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `field "title"`) || !strings.Contains(err.Error(), "comment_fault")):
			t.Errorf("%.20q: %v", tc.text, err)
		}
	}
}
