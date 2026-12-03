package heimdalld

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/cosmos/cosmos-sdk/client/flags"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	"github.com/spf13/cast"
)

// chainIDAppOptions answers the chain-id lookup so the SDK does not run its own genesis parse.
// That parse decodes every top-level value it passes into memory, and chain_id sorts after
// app_state, so on mainnet it holds the whole app_state at startup.
type chainIDAppOptions struct {
	servertypes.AppOptions
	chainID string
}

func (o chainIDAppOptions) Get(key string) interface{} {
	if key == flags.FlagChainID {
		return o.chainID
	}

	return o.AppOptions.Get(key)
}

// withGenesisChainID resolves the chain-id the way the SDK would when none is configured: from
// the genesis file at the same path. Any failure leaves the lookup to the SDK, which then
// reports it.
func withGenesisChainID(appOpts servertypes.AppOptions) servertypes.AppOptions {
	if cast.ToString(appOpts.Get(flags.FlagChainID)) != "" {
		return appOpts
	}

	chainID, err := readGenesisChainID(genesisFilePath(appOpts))
	if err != nil {
		return appOpts
	}

	return chainIDAppOptions{AppOptions: appOpts, chainID: chainID}
}

// genesisFilePath mirrors server.DefaultBaseappOptions, which joins genesis_file to the home
// directory even when it is absolute.
func genesisFilePath(appOpts servertypes.AppOptions) string {
	genesisFile, _ := appOpts.Get("genesis_file").(string)
	if genesisFile == "" {
		genesisFile = filepath.Join("config", "genesis.json")
	}

	return filepath.Join(cast.ToString(appOpts.Get(flags.FlagHome)), genesisFile)
}

func readGenesisChainID(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	chainID, err := scanChainID(f)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(chainID) == "" || len(chainID) > cmttypes.MaxChainIDLen {
		return "", fmt.Errorf("invalid genesis chain_id %q", chainID)
	}

	return chainID, nil
}

// scanChainID returns the first top-level chain_id of a genesis document. The values before it
// are skipped byte by byte, never decoded or kept, so memory stays constant whatever their size.
// It checks only the structure it walks; the full document is decoded and validated later at
// startup anyway.
func scanChainID(r io.Reader) (string, error) {
	s := &jsonScanner{r: r, buf: make([]byte, 1<<20)}
	b, err := s.nextToken()
	if err != nil {
		return "", err
	}
	if b != '{' {
		return "", errors.New("genesis is not a JSON object")
	}

	for {
		key, err := s.nextKey()
		if err != nil {
			return "", err
		}
		if key == "chain_id" {
			return s.stringValue()
		}
		if err := s.skipValue(); err != nil {
			return "", err
		}
	}
}

type jsonScanner struct {
	r        io.Reader
	buf      []byte
	pos, end int
	err      error
}

func (s *jsonScanner) fill() bool {
	for s.err == nil {
		n, err := s.r.Read(s.buf)
		s.pos, s.end, s.err = 0, n, err
		if n > 0 {
			return true
		}
	}

	return false
}

func (s *jsonScanner) next() (byte, error) {
	if s.pos == s.end && !s.fill() {
		if errors.Is(s.err, io.EOF) {
			return 0, io.ErrUnexpectedEOF
		}
		return 0, s.err
	}
	b := s.buf[s.pos]
	s.pos++

	return b, nil
}

func (s *jsonScanner) nextToken() (byte, error) {
	for {
		b, err := s.next()
		if err != nil || !isJSONSpace(b) {
			return b, err
		}
	}
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// nextKey reads the next object key and its colon.
func (s *jsonScanner) nextKey() (string, error) {
	b, err := s.nextToken()
	if b == ',' {
		b, err = s.nextToken()
	}
	if err != nil {
		return "", err
	}
	if b == '}' {
		return "", errors.New("missing chain_id in genesis file")
	}
	if b != '"' {
		return "", fmt.Errorf("expected a key in the genesis object, got %q", b)
	}

	key, err := s.decodeString()
	if err != nil {
		return "", err
	}
	if b, err := s.nextToken(); err != nil || b != ':' {
		return "", fmt.Errorf("expected ':' after genesis key %q", key)
	}

	return key, nil
}

func (s *jsonScanner) stringValue() (string, error) {
	if b, err := s.nextToken(); err != nil || b != '"' {
		return "", errors.New("genesis chain_id is not a string")
	}

	return s.decodeString()
}

// decodeString reads a string whose opening quote was consumed and unescapes it.
func (s *jsonScanner) decodeString() (string, error) {
	raw := []byte{'"'}
	escaped := false
	for {
		b, err := s.next()
		if err != nil {
			return "", err
		}
		raw = append(raw, b)
		switch {
		case escaped:
			escaped = false
		case b == '\\':
			escaped = true
		case b == '"':
			var str string
			return str, json.Unmarshal(raw, &str)
		}
	}
}

func (s *jsonScanner) skipValue() error {
	b, err := s.nextToken()
	if err != nil {
		return err
	}

	var st skipState
	switch b {
	case '"':
		st.inString = true
	case '{', '[':
		st.depth = 1
	default:
		return s.skipScalar()
	}

	for {
		if s.pos == s.end && !s.fill() {
			_, err := s.next()
			return err
		}
		n, done := st.advance(s.buf[s.pos:s.end])
		s.pos += n
		if done {
			return nil
		}
	}
}

// skipState tracks a string, object or array being skipped across buffer refills.
type skipState struct {
	depth             int
	inString, escaped bool
}

// advance consumes chunk until the value ends, returning the bytes used and whether it ended.
func (st *skipState) advance(chunk []byte) (int, bool) {
	for i, c := range chunk {
		var closed bool
		if st.inString {
			closed = st.stringByte(c) && st.depth == 0
		} else {
			closed = st.structureByte(c)
		}
		if closed {
			return i + 1, true
		}
	}

	return len(chunk), false
}

// stringByte reports whether c closes the current string.
func (st *skipState) stringByte(c byte) bool {
	switch {
	case st.escaped:
		st.escaped = false
	case c == '\\':
		st.escaped = true
	case c == '"':
		st.inString = false
		return true
	}

	return false
}

// structureByte reports whether c closes the outermost object or array.
func (st *skipState) structureByte(c byte) bool {
	switch c {
	case '"':
		st.inString = true
	case '{', '[':
		st.depth++
	case '}', ']':
		st.depth--
		return st.depth == 0
	}

	return false
}

// skipScalar passes the rest of a number, true, false or null, leaving its delimiter unread.
func (s *jsonScanner) skipScalar() error {
	for {
		b, err := s.next()
		if err != nil {
			return err
		}
		if b == ',' || b == '}' || b == ']' || isJSONSpace(b) {
			s.pos--
			return nil
		}
	}
}
