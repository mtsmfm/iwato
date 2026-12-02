package termd

// seqState follows where a terminal's output is between escape sequences
// and characters, for adding StatusClear only where it cannot split one.
type seqState struct {
	st   byte
	more int // UTF-8 continuation bytes still to come
}

const (
	seqGround byte = iota
	seqEsc
	seqEscInter
	seqCSI
	seqString // OSC, DCS, APC, PM, SOS: until BEL or ST
	seqStringEsc
)

func (s *seqState) feed(b byte) {
	if b == 0x18 || b == 0x1a { // CAN, SUB
		s.st, s.more = seqGround, 0
		return
	}
	switch s.st {
	case seqGround:
		switch {
		case b == 0x1b:
			s.st, s.more = seqEsc, 0
		case b&0xc0 == 0x80:
			s.more = max(s.more-1, 0)
		case b&0xe0 == 0xc0:
			s.more = 1
		case b&0xf0 == 0xe0:
			s.more = 2
		case b&0xf8 == 0xf0:
			s.more = 3
		default:
			s.more = 0
		}
	case seqEsc:
		switch {
		case b == '[':
			s.st = seqCSI
		case b == ']' || b == 'P' || b == '_' || b == '^' || b == 'X':
			s.st = seqString
		case b >= 0x20 && b <= 0x2f:
			s.st = seqEscInter
		case b != 0x1b:
			s.st = seqGround
		}
	case seqEscInter:
		if b >= 0x30 && b <= 0x7e {
			s.st = seqGround
		}
	case seqCSI:
		switch {
		case b == 0x1b:
			s.st = seqEsc
		case b >= 0x40 && b <= 0x7e:
			s.st = seqGround
		}
	case seqString:
		switch b {
		case 0x07:
			s.st = seqGround
		case 0x1b:
			s.st = seqStringEsc
		}
	case seqStringEsc:
		if b == '\\' {
			s.st = seqGround
		} else if b != 0x1b {
			s.st = seqString
		}
	}
}

// between tells whether the output so far ends between sequences and
// characters.
func (s *seqState) between() bool { return s.st == seqGround && s.more == 0 }

// clearer adds StatusClear to a terminal's output where it splits no
// sequence: before a chunk, or after it (pending until the first place
// that splits nothing).
type clearer struct {
	seq     seqState
	pending bool
}

// add returns chunk with a clear in front of it when before (as early as
// it fits), and after it when after.
func (c *clearer) add(chunk []byte, before, after bool) []byte {
	c.pending = c.pending || before
	if !c.pending && !after {
		for _, b := range chunk {
			c.seq.feed(b)
		}
		return chunk
	}
	out := make([]byte, 0, len(chunk)+2*len(StatusClear))
	if c.pending && c.seq.between() {
		out, c.pending = append(out, StatusClear...), false
	}
	for _, b := range chunk {
		c.seq.feed(b)
		out = append(out, b)
		if c.pending && c.seq.between() {
			out, c.pending = append(out, StatusClear...), false
		}
	}
	if after {
		if c.seq.between() {
			out = append(out, StatusClear...)
		} else {
			c.pending = true
		}
	}
	return out
}
