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
// are validated byte by byte but never decoded or kept, so memory stays constant whatever their
// size. Like the SDK parser, it stops at chain_id and doesn't read the rest.
func scanChainID(r io.Reader) (string, error) {
	s := &jsonScanner{r: r, buf: make([]byte, 1<<20)}
	b, err := s.nextToken()
	if err != nil {
		return "", err
	}
	if b != '{' {
		return "", errors.New("genesis is not a JSON object")
	}

	for first := true; ; first = false {
		key, err := s.nextKey(first)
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

// maxEmptyReads matches bufio's limit on a reader that keeps returning 0, nil.
const maxEmptyReads = 100

// fill refills the buffer; once a read has failed, it keeps failing.
func (s *jsonScanner) fill() bool {
	for i := 0; s.err == nil; i++ {
		if i == maxEmptyReads {
			s.err = io.ErrNoProgress
			break
		}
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

// nextKey reads the next object key, the comma before it unless it is the first, and its colon.
func (s *jsonScanner) nextKey(first bool) (string, error) {
	if err := s.keyStart(first); err != nil {
		return "", err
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

// keyStart consumes everything up to and including the opening quote of the next key.
func (s *jsonScanner) keyStart(first bool) error {
	b, err := s.nextToken()
	if err != nil {
		return err
	}
	if b == '}' {
		return errMissingChainID
	}
	if !first {
		if b != ',' {
			return fmt.Errorf("expected ',' between genesis keys, got %q", b)
		}
		if b, err = s.nextToken(); err != nil {
			return err
		}
	}
	if b != '"' {
		return fmt.Errorf("expected a key in the genesis object, got %q", b)
	}

	return nil
}

var errMissingChainID = errors.New("missing chain_id in genesis file")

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
			err := json.Unmarshal(raw, &str)
			return str, err
		}
	}
}

func (s *jsonScanner) skipValue() error {
	v := valueSkipper{state: stValue}
	for {
		if s.pos == s.end && !s.fill() {
			_, err := s.next()
			return err
		}
		n, done, err := v.advance(s.buf[s.pos:s.end])
		s.pos += n
		if err != nil || done {
			return err
		}
	}
}
