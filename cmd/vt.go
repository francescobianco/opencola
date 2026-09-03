package cmd

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A minimal VT emulator, just enough to follow the freebuff TUI.
//
// Freebuff drives an alternate-screen UI with absolute cursor positioning and
// synchronized-output frames (CSI ?2026h/l). opencola never relays those bytes
// to the user: it feeds them here instead, and reads the resulting screen.

type vtScreen struct {
	rows, cols int
	cells      [][]rune
	cx, cy     int
	savedX     int
	savedY     int
	top, bot   int // scroll region, inclusive, 0-based

	// reply writes terminal responses (cursor reports) back to the pty.
	reply func([]byte)
	// onFrame fires when a synchronized frame ends.
	onFrame func()

	state   vtState
	params  []byte
	interm  []byte
	osc     []byte
	pending []byte // incomplete UTF-8 tail
}

type vtState int

const (
	vtGround vtState = iota
	vtEscape
	vtCSI
	vtOSC
	vtOSCEsc
)

func newVTScreen(rows, cols int) *vtScreen {
	s := &vtScreen{rows: rows, cols: cols}
	s.reset()
	return s
}

func (s *vtScreen) reset() {
	s.cells = make([][]rune, s.rows)
	for y := range s.cells {
		s.cells[y] = blankRow(s.cols)
	}
	s.cx, s.cy = 0, 0
	s.top, s.bot = 0, s.rows-1
}

func blankRow(cols int) []rune {
	row := make([]rune, cols)
	for x := range row {
		row[x] = ' '
	}
	return row
}

func (s *vtScreen) resize(rows, cols int) {
	if rows == s.rows && cols == s.cols {
		return
	}
	s.rows, s.cols = rows, cols
	s.reset()
}

// Lines returns the screen as text, with trailing blanks trimmed per line.
func (s *vtScreen) Lines() []string {
	out := make([]string, s.rows)
	for y := 0; y < s.rows; y++ {
		out[y] = strings.TrimRight(string(s.cells[y]), " ")
	}
	return out
}

func (s *vtScreen) Write(p []byte) {
	if len(s.pending) > 0 {
		p = append(s.pending, p...)
		s.pending = nil
	}

	for i := 0; i < len(p); {
		b := p[i]

		switch s.state {
		case vtGround:
			switch {
			case b == 0x1b:
				s.state = vtEscape
				i++
			case b < 0x20 || b == 0x7f:
				s.control(b)
				i++
			case b < 0x80:
				s.put(rune(b), 1)
				i++
			default:
				r, size := utf8.DecodeRune(p[i:])
				if r == utf8.RuneError && size <= 1 {
					// Either a broken byte or a rune split across reads.
					if len(p)-i < utf8.UTFMax {
						s.pending = append(s.pending, p[i:]...)
						return
					}
					i++
					continue
				}
				s.put(r, runeWidth(r))
				i += size
			}

		case vtEscape:
			s.state = vtGround
			switch b {
			case '[':
				s.params = s.params[:0]
				s.interm = s.interm[:0]
				s.state = vtCSI
			case ']':
				s.osc = s.osc[:0]
				s.state = vtOSC
			case '7':
				s.savedX, s.savedY = s.cx, s.cy
			case '8':
				s.cx, s.cy = s.savedX, s.savedY
			case 'M':
				s.reverseIndex()
			case 'c':
				s.reset()
			}
			i++

		case vtCSI:
			switch {
			case b >= 0x30 && b <= 0x3f:
				s.params = append(s.params, b)
				i++
			case b >= 0x20 && b <= 0x2f:
				s.interm = append(s.interm, b)
				i++
			case b >= 0x40 && b <= 0x7e:
				s.csi(b)
				s.state = vtGround
				i++
			default:
				// Control characters stay live inside a sequence.
				s.control(b)
				i++
			}

		case vtOSC:
			switch b {
			case 0x07:
				s.oscDispatch()
				s.state = vtGround
				i++
			case 0x1b:
				s.state = vtOSCEsc
				i++
			default:
				s.osc = append(s.osc, b)
				i++
			}

		case vtOSCEsc:
			// ESC \ terminates the string; anything else was a false alarm.
			s.oscDispatch()
			s.state = vtGround
			if b != '\\' {
				continue
			}
			i++
		}
	}
}

func (s *vtScreen) control(b byte) {
	switch b {
	case '\r':
		s.cx = 0
	case '\n', 0x0b, 0x0c:
		s.lineFeed()
	case '\b':
		if s.cx > 0 {
			s.cx--
		}
	case '\t':
		s.cx = min((s.cx/8+1)*8, s.cols-1)
	}
}

func (s *vtScreen) put(r rune, w int) {
	if w == 0 {
		return
	}
	if s.cx+w > s.cols {
		s.cx = 0
		s.lineFeed()
	}
	if s.cy < 0 || s.cy >= s.rows {
		return
	}
	s.cells[s.cy][s.cx] = r
	for k := 1; k < w && s.cx+k < s.cols; k++ {
		// A wide glyph owns its trailing cell; keep it blank, not stale.
		s.cells[s.cy][s.cx+k] = 0
	}
	s.cx += w
	if s.cx > s.cols {
		s.cx = s.cols
	}
}

func (s *vtScreen) lineFeed() {
	if s.cy == s.bot {
		s.scrollUp(1)
		return
	}
	if s.cy < s.rows-1 {
		s.cy++
	}
}

func (s *vtScreen) reverseIndex() {
	if s.cy == s.top {
		s.scrollDown(1)
		return
	}
	if s.cy > 0 {
		s.cy--
	}
}

func (s *vtScreen) scrollUp(n int) {
	for i := 0; i < n; i++ {
		copy(s.cells[s.top:s.bot], s.cells[s.top+1:s.bot+1])
		s.cells[s.bot] = blankRow(s.cols)
	}
}

func (s *vtScreen) scrollDown(n int) {
	for i := 0; i < n; i++ {
		copy(s.cells[s.top+1:s.bot+1], s.cells[s.top:s.bot])
		s.cells[s.top] = blankRow(s.cols)
	}
}

func (s *vtScreen) param(idx, def int) int {
	fields := strings.Split(strings.TrimPrefix(string(s.params), "?"), ";")
	if idx >= len(fields) {
		return def
	}
	v, err := strconv.Atoi(fields[idx])
	if err != nil || v == 0 && def != 0 && fields[idx] == "" {
		return def
	}
	if fields[idx] == "" {
		return def
	}
	return v
}

func (s *vtScreen) csi(final byte) {
	private := strings.HasPrefix(string(s.params), "?")

	if private {
		s.privateMode(final)
		return
	}
	if len(s.interm) > 0 {
		return
	}

	switch final {
	case 'H', 'f':
		s.cy = clamp(s.param(0, 1)-1, 0, s.rows-1)
		s.cx = clamp(s.param(1, 1)-1, 0, s.cols-1)
	case 'A':
		s.cy = clamp(s.cy-max(s.param(0, 1), 1), 0, s.rows-1)
	case 'B':
		s.cy = clamp(s.cy+max(s.param(0, 1), 1), 0, s.rows-1)
	case 'C':
		s.cx = clamp(s.cx+max(s.param(0, 1), 1), 0, s.cols-1)
	case 'D':
		s.cx = clamp(s.cx-max(s.param(0, 1), 1), 0, s.cols-1)
	case 'E':
		s.cy = clamp(s.cy+max(s.param(0, 1), 1), 0, s.rows-1)
		s.cx = 0
	case 'F':
		s.cy = clamp(s.cy-max(s.param(0, 1), 1), 0, s.rows-1)
		s.cx = 0
	case 'G', '`':
		s.cx = clamp(s.param(0, 1)-1, 0, s.cols-1)
	case 'd':
		s.cy = clamp(s.param(0, 1)-1, 0, s.rows-1)
	case 'J':
		s.eraseDisplay(s.param(0, 0))
	case 'K':
		s.eraseLine(s.param(0, 0))
	case 'L':
		s.insertLines(max(s.param(0, 1), 1))
	case 'M':
		s.deleteLines(max(s.param(0, 1), 1))
	case 'P':
		s.deleteChars(max(s.param(0, 1), 1))
	case '@':
		s.insertChars(max(s.param(0, 1), 1))
	case 'X':
		s.eraseChars(max(s.param(0, 1), 1))
	case 'S':
		s.scrollUp(max(s.param(0, 1), 1))
	case 'T':
		s.scrollDown(max(s.param(0, 1), 1))
	case 'r':
		top := clamp(s.param(0, 1)-1, 0, s.rows-1)
		bot := clamp(s.param(1, s.rows)-1, 0, s.rows-1)
		if top < bot {
			s.top, s.bot = top, bot
		}
		s.cx, s.cy = 0, s.top
	case 's':
		s.savedX, s.savedY = s.cx, s.cy
	case 'u':
		s.cx, s.cy = s.savedX, s.savedY
	case 'n':
		if s.param(0, 0) == 6 && s.reply != nil {
			s.reply([]byte(fmt.Sprintf("\x1b[%d;%dR", s.cy+1, s.cx+1)))
		}
	case 't':
		if s.reply == nil {
			return
		}
		switch s.param(0, 0) {
		case 14: // text area size in pixels, assume an 8x16 cell
			s.reply([]byte(fmt.Sprintf("\x1b[4;%d;%dt", s.rows*16, s.cols*8)))
		case 18: // text area size in characters
			s.reply([]byte(fmt.Sprintf("\x1b[8;%d;%dt", s.rows, s.cols)))
		}
	}
}

func (s *vtScreen) privateMode(final byte) {
	if final != 'h' && final != 'l' {
		return
	}
	for _, field := range strings.Split(strings.TrimPrefix(string(s.params), "?"), ";") {
		switch field {
		case "1049", "47", "1047":
			// Entering or leaving the alternate screen starts a clean canvas.
			s.reset()
		case "2026":
			if final == 'l' && s.onFrame != nil {
				s.onFrame()
			}
		}
	}
}

func (s *vtScreen) eraseDisplay(mode int) {
	switch mode {
	case 0:
		s.eraseLine(0)
		for y := s.cy + 1; y < s.rows; y++ {
			s.cells[y] = blankRow(s.cols)
		}
	case 1:
		s.eraseLine(1)
		for y := 0; y < s.cy; y++ {
			s.cells[y] = blankRow(s.cols)
		}
	default:
		for y := 0; y < s.rows; y++ {
			s.cells[y] = blankRow(s.cols)
		}
	}
}

func (s *vtScreen) eraseLine(mode int) {
	if s.cy < 0 || s.cy >= s.rows {
		return
	}
	row := s.cells[s.cy]
	switch mode {
	case 0:
		for x := s.cx; x < s.cols; x++ {
			row[x] = ' '
		}
	case 1:
		for x := 0; x <= s.cx && x < s.cols; x++ {
			row[x] = ' '
		}
	default:
		s.cells[s.cy] = blankRow(s.cols)
	}
}

func (s *vtScreen) eraseChars(n int) {
	if s.cy < 0 || s.cy >= s.rows {
		return
	}
	for x := s.cx; x < s.cx+n && x < s.cols; x++ {
		s.cells[s.cy][x] = ' '
	}
}

func (s *vtScreen) insertChars(n int) {
	if s.cy < 0 || s.cy >= s.rows {
		return
	}
	row := s.cells[s.cy]
	for x := s.cols - 1; x >= s.cx+n; x-- {
		row[x] = row[x-n]
	}
	for x := s.cx; x < s.cx+n && x < s.cols; x++ {
		row[x] = ' '
	}
}

func (s *vtScreen) deleteChars(n int) {
	if s.cy < 0 || s.cy >= s.rows {
		return
	}
	row := s.cells[s.cy]
	for x := s.cx; x < s.cols; x++ {
		if x+n < s.cols {
			row[x] = row[x+n]
		} else {
			row[x] = ' '
		}
	}
}

func (s *vtScreen) insertLines(n int) {
	if s.cy < s.top || s.cy > s.bot {
		return
	}
	for i := 0; i < n; i++ {
		copy(s.cells[s.cy+1:s.bot+1], s.cells[s.cy:s.bot])
		s.cells[s.cy] = blankRow(s.cols)
	}
}

func (s *vtScreen) deleteLines(n int) {
	if s.cy < s.top || s.cy > s.bot {
		return
	}
	for i := 0; i < n; i++ {
		copy(s.cells[s.cy:s.bot], s.cells[s.cy+1:s.bot+1])
		s.cells[s.bot] = blankRow(s.cols)
	}
}

// oscDispatch handles the operating system commands freebuff actually uses.
// OSC 66 (text sizing) carries text to draw; the rest are capability probes we
// deliberately leave unanswered.
func (s *vtScreen) oscDispatch() {
	payload := string(s.osc)
	s.osc = s.osc[:0]

	if !strings.HasPrefix(payload, "66;") {
		return
	}
	rest := payload[len("66;"):]
	idx := strings.Index(rest, ";")
	if idx < 0 {
		return
	}
	for _, r := range rest[idx+1:] {
		s.put(r, runeWidth(r))
	}
}

// runeWidth is a compact wcwidth: zero for combining marks, two for the CJK
// and emoji ranges a TUI is likely to draw, one otherwise.
func runeWidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r < 0x20:
		return 0
	case r >= 0x0300 && r <= 0x036f: // combining diacriticals
		return 0
	case r == 0x200d || r == 0xfe0f || r == 0xfe0e: // ZWJ, variation selectors
		return 0
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe6f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f,
		r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
