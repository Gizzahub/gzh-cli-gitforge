// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"strings"
	"testing"
)

func TestCrossMergeBatch(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	tips := []string{a, b}
	if input, ok := mergeInput(b, tips); !ok || input != b+" "+a+"\n"+b+" "+b+"\n" {
		t.Fatal("wrong merge stream")
	}
	if _, ok := mergeInput(a, []string{b + "\n"}); ok {
		t.Fatal("accepted injected line")
	}
	results := map[string]crossResult{}
	clean := "1\x00" + a + "\x00\x00"
	conflict := "0\x00" + b + "\x00one\nfile\x00two\x00\x00"
	if !parseMergeBatch(clean+conflict, tips, results) || !results[a].clean || results[b].clean {
		t.Fatal("wrong merge statuses")
	}
	for _, bad := range []string{clean, clean + clean + "extra", clean + conflict[:len(conflict)-1], "2" + clean[1:] + clean, "1\x00bad\x00\x00" + clean} {
		if parseMergeBatch(bad, tips, results) {
			t.Fatal("accepted malformed result")
		}
	}
}
