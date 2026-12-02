package termd

import (
	"strings"
	"testing"
)

func TestClearSplitsNoSequence(t *testing.T) {
	const C = "<C>"
	for _, c := range []struct {
		name          string
		chunks        []string
		before, after []bool
		want          string
	}{
		{"before, between", []string{"ab"}, []bool{true}, []bool{false}, C + "ab"},
		{"after, between", []string{"ab"}, []bool{false}, []bool{true}, "ab" + C},
		{"after a split CSI", []string{"x\x1b[38;2;12", "5mtext"}, []bool{false, false}, []bool{true, false}, "x\x1b[38;2;125m" + C + "text"},
		{"before, inside an OSC", []string{"\x1b]0;tit", "le\x07ab"}, []bool{false, true}, []bool{false, false}, "\x1b]0;title\x07" + C + "ab"},
		{"after a split character", []string{"é"[:1], "é"[1:] + "z"}, []bool{false, false}, []bool{true, false}, "é" + C + "z"},
		{"after an ST", []string{"\x1b]7501;state=done\x1b\\"}, []bool{false}, []bool{true}, "\x1b]7501;state=done\x1b\\" + C},
	} {
		var cl clearer
		var got strings.Builder
		for i, ch := range c.chunks {
			got.Write(cl.add([]byte(ch), c.before[i], c.after[i]))
		}
		if g := strings.ReplaceAll(got.String(), StatusClear, C); g != c.want {
			t.Errorf("%s: %q, want %q", c.name, g, c.want)
		}
	}
}
