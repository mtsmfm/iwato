package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogRingKeepsLinesAndFollows(t *testing.T) {
	var r logRing
	fmt.Fprint(&r, "one\ntwo\r\nthr")
	if lines, next := r.since(-1); strings.Join(lines, "|") != "one|two" || next != 2 {
		t.Fatal(lines, next)
	}
	fmt.Fprint(&r, "ee\n")
	if lines, next := r.since(2); strings.Join(lines, "|") != "three" || next != 3 {
		t.Fatal(lines, next)
	}
	for i := 0; i < logRingLines+5; i++ {
		fmt.Fprintln(&r, i)
	}
	if lines, _ := r.since(0); len(lines) != logRingLines || lines[0] != "5" {
		t.Fatal(len(lines), lines[0])
	}
}
