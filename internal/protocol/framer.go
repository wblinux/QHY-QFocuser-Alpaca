package protocol

// MaxFrameBytes bounds a single raw JSON frame from the serial stream so
// line noise or a wedged UART can never grow memory without bound.
const MaxFrameBytes = 512

// Framer extracts flat or nested {...} JSON frames from an arbitrary byte stream,
// handling sticky back-to-back frames, byte-by-byte fragments, leading garbage,
// quoted braces/escapes, and truncated/overlong corrupt prefixes.
type Framer struct {
	buf            []byte
	depth          int
	inString       bool
	escape         bool
	lastSigByte    byte
	framesDecoded  uint64
	droppedBytes   uint64
	overflowResets uint64
}

// Feed ingests raw serial bytes and returns any complete {...} JSON frames extracted.
func (f *Framer) Feed(chunk []byte) []string {
	var out []string
	for _, b := range chunk {
		if f.depth == 0 {
			if b == '{' {
				f.buf = append(f.buf[:0], '{')
				f.depth = 1
				f.inString = false
				f.escape = false
				f.lastSigByte = '{'
			} else if b != '\r' && b != '\n' && b != ' ' && b != '\t' {
				f.droppedBytes++
			}
			continue
		}

		// Inside an active frame (f.depth > 0)
		if f.inString {
			f.buf = append(f.buf, b)
			if f.escape {
				f.escape = false
			} else if b == '\\' {
				f.escape = true
			} else if b == '"' {
				f.inString = false
				f.lastSigByte = '"'
			}
			if len(f.buf) > MaxFrameBytes {
				f.droppedBytes += uint64(len(f.buf))
				f.overflowResets++
				f.Reset()
			}
			continue
		}

		// Outside quoted string while inside {...}
		switch b {
		case '"':
			f.inString = true
			f.buf = append(f.buf, b)
			f.lastSigByte = '"'
		case '{':
			// In valid JSON an inner object can only follow ':' or '[' or ','.
			// In Q-Focuser frames, an unquoted '{' anywhere else means the prior
			// frame was truncated on the wire before its '}' arrived.
			if f.lastSigByte == ':' || f.lastSigByte == '[' {
				f.depth++
				f.buf = append(f.buf, b)
				f.lastSigByte = '{'
			} else {
				f.droppedBytes += uint64(len(f.buf))
				f.overflowResets++
				f.buf = append(f.buf[:0], '{')
				f.depth = 1
				f.inString = false
				f.escape = false
				f.lastSigByte = '{'
			}
		case '}':
			f.buf = append(f.buf, b)
			f.depth--
			f.lastSigByte = '}'
			if f.depth == 0 {
				frame := string(f.buf)
				f.buf = f.buf[:0]
				f.framesDecoded++
				out = append(out, frame)
			}
		default:
			f.buf = append(f.buf, b)
			if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
				f.lastSigByte = b
			}
		}

		if f.depth > 0 && len(f.buf) > MaxFrameBytes {
			f.droppedBytes += uint64(len(f.buf))
			f.overflowResets++
			f.Reset()
		}
	}
	return out
}

// Reset clears any partial frame state (e.g. on timeout/reconnect).
func (f *Framer) Reset() {
	f.buf = f.buf[:0]
	f.depth = 0
	f.inString = false
	f.escape = false
	f.lastSigByte = 0
}

func (f *Framer) FramesDecoded() uint64  { return f.framesDecoded }
func (f *Framer) DroppedBytes() uint64   { return f.droppedBytes }
func (f *Framer) OverflowResets() uint64 { return f.overflowResets }
