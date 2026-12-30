package heimdalld

import "fmt"

// maxSkipDepth matches encoding/json's nesting limit.
const maxSkipDepth = 10000

type skipStep uint8

const (
	stValue skipStep = iota
	stValueOrClose
	stKey
	stKeyOrClose
	stColon
	stAfter
	stString
	stEscape
	stUnicode
	stLiteral
	stNumMinus
	stNumZero
	stNumInt
	stNumDot
	stNumFrac
	stNumExp
	stNumExpSign
	stNumExpDigits
	stDone
)

var literals = map[byte]string{'t': "true", 'f': "false", 'n': "null"}

// valueSkipper validates one JSON value byte by byte without keeping it, so a
// genesis whose skipped values are malformed fails like the SDK parser would.
// It holds only the stack of open containers.
type valueSkipper struct {
	state skipStep
	stack []byte
	isKey bool
	lit   string
	hex   int
}

// advance consumes chunk until the value ends. A number ends at the byte after
// it, which is left unconsumed.
func (v *valueSkipper) advance(chunk []byte) (int, bool, error) {
	i := 0
	for i < len(chunk) && v.state != stDone {
		n, err := v.consume(chunk[i:])
		if err != nil {
			return i, false, err
		}
		i += n
	}

	return i, v.state == stDone, nil
}

// consume takes a run of plain string bytes, or one byte, and returns how many
// it used: none when the byte ended a number and belongs to what follows it.
func (v *valueSkipper) consume(chunk []byte) (int, error) {
	if v.state == stString {
		if n := plainStringBytes(chunk); n > 0 {
			return n, nil
		}
	}
	reprocess, err := v.step(chunk[0])
	if reprocess || err != nil {
		return 0, err
	}

	return 1, nil
}

func plainStringBytes(chunk []byte) int {
	for i, c := range chunk {
		if c < 0x20 || c == '"' || c == '\\' {
			return i
		}
	}

	return len(chunk)
}

func (v *valueSkipper) step(c byte) (bool, error) {
	switch v.state {
	case stValue, stValueOrClose:
		return false, v.valueStart(c)
	case stKey, stKeyOrClose, stColon, stAfter:
		return false, v.structural(c)
	case stString:
		return false, v.stringByte(c)
	case stEscape, stUnicode:
		return false, v.escapeByte(c)
	case stLiteral:
		return false, v.literalByte(c)
	case stNumMinus, stNumZero, stNumInt:
		return v.intByte(c)
	default:
		return v.fracExpByte(c)
	}
}

func (v *valueSkipper) valueStart(c byte) error {
	switch {
	case isJSONSpace(c):
	case c == ']' && v.state == stValueOrClose:
		return v.closeContainer('[')
	case c == '{' || c == '[':
		return v.open(c)
	case c == '"':
		v.state, v.isKey = stString, false
	case c == '-':
		v.state = stNumMinus
	case c == '0':
		v.state = stNumZero
	case c >= '1' && c <= '9':
		v.state = stNumInt
	default:
		return v.literalStart(c)
	}

	return nil
}

func (v *valueSkipper) literalStart(c byte) error {
	literal, ok := literals[c]
	if !ok {
		return syntaxError(c)
	}
	v.state, v.lit = stLiteral, literal[1:]

	return nil
}

func (v *valueSkipper) literalByte(c byte) error {
	if c != v.lit[0] {
		return syntaxError(c)
	}
	if v.lit = v.lit[1:]; v.lit == "" {
		v.valueDone()
	}

	return nil
}

func (v *valueSkipper) structural(c byte) error {
	switch {
	case isJSONSpace(c):
	case v.state == stAfter:
		return v.afterValue(c)
	case v.state == stColon && c == ':':
		v.state = stValue
	case v.state == stKeyOrClose && c == '}':
		return v.closeContainer('{')
	case v.state != stColon && c == '"':
		v.state, v.isKey = stString, true
	default:
		return syntaxError(c)
	}

	return nil
}

func (v *valueSkipper) afterValue(c byte) error {
	switch c {
	case ',':
		v.state = stValue
		if v.stack[len(v.stack)-1] == '{' {
			v.state = stKey
		}
	case '}':
		return v.closeContainer('{')
	case ']':
		return v.closeContainer('[')
	default:
		return syntaxError(c)
	}

	return nil
}

func (v *valueSkipper) open(c byte) error {
	if len(v.stack) == maxSkipDepth {
		return fmt.Errorf("genesis JSON nested deeper than %d", maxSkipDepth)
	}
	v.stack = append(v.stack, c)
	v.state = stValueOrClose
	if c == '{' {
		v.state = stKeyOrClose
	}

	return nil
}

func (v *valueSkipper) closeContainer(open byte) error {
	if v.stack[len(v.stack)-1] != open {
		return syntaxError(map[byte]byte{'{': '}', '[': ']'}[open])
	}
	v.stack = v.stack[:len(v.stack)-1]
	v.valueDone()

	return nil
}

func (v *valueSkipper) valueDone() {
	v.state = stAfter
	if len(v.stack) == 0 {
		v.state = stDone
	}
}

func (v *valueSkipper) stringByte(c byte) error {
	switch {
	case c == '"' && v.isKey:
		v.state = stColon
	case c == '"':
		v.valueDone()
	case c == '\\':
		v.state = stEscape
	default:
		return syntaxError(c)
	}

	return nil
}

func (v *valueSkipper) escapeByte(c byte) error {
	switch {
	case v.state == stUnicode && isHexDigit(c):
		if v.hex--; v.hex == 0 {
			v.state = stString
		}
	case v.state == stUnicode:
		return syntaxError(c)
	case c == 'u':
		v.state, v.hex = stUnicode, 4
	case c == '"' || c == '\\' || c == '/' || c == 'b' || c == 'f' || c == 'n' || c == 'r' || c == 't':
		v.state = stString
	default:
		return syntaxError(c)
	}

	return nil
}

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// intByte handles the sign and integer part of a number.
func (v *valueSkipper) intByte(c byte) (bool, error) {
	switch {
	case v.state == stNumMinus && c == '0':
		v.state = stNumZero
	case v.state == stNumMinus && isDigit(c):
		v.state = stNumInt
	case v.state == stNumMinus:
		return false, syntaxError(c)
	case v.state == stNumInt && isDigit(c):
	default:
		return v.numberSuffix(c, true)
	}

	return false, nil
}

// fracExpByte handles the fraction and exponent of a number.
func (v *valueSkipper) fracExpByte(c byte) (bool, error) {
	switch {
	case isDigit(c) && (v.state == stNumDot || v.state == stNumFrac):
		v.state = stNumFrac
	case isDigit(c) && v.state != stNumFrac:
		v.state = stNumExpDigits
	case v.state == stNumExp && (c == '+' || c == '-'):
		v.state = stNumExpSign
	case v.state == stNumFrac:
		return v.numberSuffix(c, false)
	case v.state == stNumExpDigits:
		v.valueDone()
		return true, nil
	default:
		return false, syntaxError(c)
	}

	return false, nil
}

// numberSuffix handles the byte after complete digits: a fraction (allowed
// only after the integer part), an exponent, or the end of the number.
func (v *valueSkipper) numberSuffix(c byte, intPart bool) (bool, error) {
	switch {
	case c == '.' && intPart:
		v.state = stNumDot
	case c == 'e' || c == 'E':
		v.state = stNumExp
	default:
		v.valueDone()
		return true, nil
	}

	return false, nil
}

func syntaxError(c byte) error {
	return fmt.Errorf("invalid character %q in genesis JSON", c)
}
