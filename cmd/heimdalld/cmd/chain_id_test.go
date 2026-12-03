package heimdalld

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"cosmossdk.io/log"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/server"
	genutiltypes "github.com/cosmos/cosmos-sdk/x/genutil/types"
	"github.com/spf13/cast"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

const trickyAppState = `{"a":"} ] { [ , : \" \\","b":[1,-2.5e+3,true,false,null,{"c":[]},[[{}]]],` +
	`"chain_id":"not-top-level","d":"\\","e":"\u0022chain_id\u0022: \"x\""}`

func TestScanChainID(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{name: "first key", doc: `{"chain_id":"heimdallv2-137","app_state":{}}`, want: "heimdallv2-137"},
		{name: "after a nested app_state", doc: `{"app_hash":"","app_state":` + trickyAppState + `,"chain_id":"heimdallv2-80002"}`, want: "heimdallv2-80002"},
		{name: "whitespace everywhere", doc: " \n{\t\"app_state\" :\r\n " + trickyAppState + " ,\n \"initial_height\" : 1 , \"chain_id\" :\n\"devnet-1\" }\n", want: "devnet-1"},
		{name: "scalars before it", doc: `{"a":1,"b":true,"c":null,"d":-0.5e-3,"chain_id":"c-1"}`, want: "c-1"},
		{name: "escaped key and value", doc: `{"chain\u005fid":"dev\u002dnet"}`, want: "dev-net"},
		{name: "first of duplicate keys", doc: `{"chain_id":"first","chain_id":"second"}`, want: "first"},
		{name: "empty key before it", doc: `{"":"a","chain_id":"x"}`, want: "x"},
		{name: "escaped quote in a key", doc: `{"k\"ey":1,"chain_id":"x"}`, want: "x"},
		{name: "fake chain_id inside a skipped string", doc: `{"note":"x\",\"chain_id\":\"evil","chain_id":"good"}`, want: "good"},
		{
			name: "every value form",
			doc: `{"n":[0,-0,7,9,90,-12,1.5e10,1E+2,2e-3,0.0,-12.34E5,10],"o":{},"a":[],"s":"\u09af\uAF00\uFfFf\u00e9\u00C9\/\b\f\n\r\t\"\\",` +
				`"m":[{}, [ ] , { "k" : [ ] , "l" : null } ],"t":true,"f":false,"z":null,"chain_id":"x"}`,
			want: "x",
		},
		{name: "a scalar right before it", doc: `{"a":-1.5E-7 ,"chain_id":"x"}`, want: "x"},
		{name: "a string value", doc: `{"a":"","chain_id":"x"}`, want: "x"},
		{name: "nested to the limit", doc: `{"a":` + strings.Repeat("[", maxSkipDepth) + strings.Repeat("]", maxSkipDepth) + `,"chain_id":"x"}`, want: "x"},
		{name: "tail is not read", doc: `{"chain_id":"x",]`, want: "x"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sdk, err := genutiltypes.ParseChainIDFromGenesis(strings.NewReader(tc.doc))
			require.NoError(t, err)
			require.Equal(t, tc.want, sdk, "test case disagrees with the SDK parser")

			got, err := scanChainID(strings.NewReader(tc.doc))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)

			got, err = scanChainID(iotest.OneByteReader(strings.NewReader(tc.doc)))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestScanChainIDErrors(t *testing.T) {
	eof := io.ErrUnexpectedEOF
	tests := []struct {
		name string
		doc  string
		is   error
		want string
	}{
		{name: "empty", doc: ``, is: eof},
		{name: "not an object", doc: `["chain_id"]`, want: "not a JSON object"},
		{name: "empty object", doc: `{}`, is: errMissingChainID},
		{name: "missing", doc: `{"app_state":{"chain_id":"nested"}}`, is: errMissingChainID},
		{name: "not a string", doc: `{"chain_id":137}`, want: "chain_id is not a string"},
		{name: "key without colon", doc: `{"chain_id" "x"}`, want: "expected ':'"},
		{name: "non-string key", doc: `{1:"x"}`, want: "expected a key"},
		{name: "missing comma", doc: `{"a":1 "chain_id":"x"}`, want: "expected ','"},
		{name: "truncated in a string", doc: `{"app_state":"abc`, is: eof},
		{name: "truncated after an escape", doc: `{"app_state":"abc\`, is: eof},
		{name: "truncated in a container", doc: `{"app_state":{"a":[1,2`, is: eof},
		{name: "truncated in a scalar", doc: `{"a":123`, is: eof},
		{name: "truncated in a key", doc: `{"chain_`, is: eof},
		{name: "truncated in the value", doc: `{"chain_id":"heimdall`, is: eof},
		{name: "truncated before the value", doc: `{"chain_id":`, want: "chain_id is not a string"},
		{name: "truncated after a value", doc: `{"a":"b"`, is: eof},
		{name: "truncated after a comma", doc: `{"a":"b",`, is: eof},
		{name: "bad escape in the value", doc: `{"chain_id":"\q"}`, want: "invalid character 'q'"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, r := range []io.Reader{strings.NewReader(tc.doc), iotest.OneByteReader(strings.NewReader(tc.doc))} {
				_, err := scanChainID(r)
				if tc.is != nil {
					require.ErrorIs(t, err, tc.is)
				} else {
					require.ErrorContains(t, err, tc.want)
				}
			}
		})
	}
}

type emptyReader struct{ reads int }

func (r *emptyReader) Read([]byte) (int, error) {
	r.reads++
	return 0, nil
}

func TestScanChainIDStopsOnAReaderWithoutProgress(t *testing.T) {
	r := &emptyReader{}
	_, err := scanChainID(r)
	require.ErrorIs(t, err, io.ErrNoProgress)
	require.Equal(t, maxEmptyReads, r.reads)
}

// Each document has a valid chain_id after a malformed value or separator. The SDK parser
// rejects it, so the scanner must too, leaving the SDK fallback to report the error.
func TestScanChainIDRejectsMalformedLikeSDK(t *testing.T) {
	// value -> the character the scanner must report; each is followed by a valid chain_id.
	values := map[string]struct{ value, bad string }{
		"mismatched close":         {`{"a":1]`, `']'`},
		"mismatched open":          {`[1}`, `'}'`},
		"close without open":       {`[}]`, `'}'`},
		"missing comma in object":  {`{"b":1 "c":2}`, `'"'`},
		"missing comma in array":   {`[1 2]`, `'2'`},
		"trailing comma in object": {`{"b":1,}`, `'}'`},
		"trailing comma in array":  {`[1,]`, `']'`},
		"leading comma in array":   {`[,1]`, `','`},
		"double comma":             {`[1,,2]`, `','`},
		"key without colon":        {`{"b"}`, `'}'`},
		"key without value":        {`{"b":}`, `'}'`},
		"double colon":             {`{"b"::1}`, `':'`},
		"non-string key":           {`{1:2}`, `'1'`},
		"value as key":             {`{"b":"c":"d"}`, `':'`},
		"leading zero":             {`01`, `'1'`},
		"negative leading zero":    {`-01`, `'1'`},
		"lone minus":               {`-`, `','`},
		"minus then letter":        {`-a`, `'a'`},
		"bare dot":                 {`.5`, `'.'`},
		"plus sign":                {`+1`, `'+'`},
		"dot without digits":       {`1.`, `','`},
		"dot then exponent":        {`1.e3`, `'e'`},
		"two dots":                 {`[1.2.3]`, `'.'`},
		"exponent without digits":  {`1e`, `','`},
		"exponent sign only":       {`1e+`, `','`},
		"exponent then dot":        {`[1e2.5]`, `'.'`},
		"slash after a digit":      {`[1/]`, `'/'`},
		"colon after a digit":      {`[9:]`, `':'`},
		"truncated literal":        {`tru`, `','`},
		"literal with suffix":      {`[truex]`, `'x'`},
		"wrong literal":            {`nul1`, `'1'`},
		"capitalized literal":      {`True`, `'T'`},
		"bad escape":               {`"\x"`, `'x'`},
		"slash in unicode escape":  {`"\u0/00"`, `'/'`},
		"colon in unicode escape":  {`"\u0:00"`, `':'`},
		"backtick in unicode":      {"\"\\u0`00\"", "'`'"},
		"g in unicode escape":      {`"\u12g4"`, `'g'`},
		"at sign in unicode":       {`"\u0@00"`, `'@'`},
		"G in unicode escape":      {`"\u0G00"`, `'G'`},
		"short unicode escape":     {`"\u12"`, `'"'`},
		"raw control char":         {"\"a\x01b\"", `'\x01'`},
		"raw newline":              {"\"a\nb\"", `'\n'`},
		"unknown token":            {`@`, `'@'`},
		"too deep":                 {strings.Repeat("[", maxSkipDepth+1) + strings.Repeat("]", maxSkipDepth+1), "nested deeper"},
	}
	docs := map[string]struct{ doc, bad string }{
		"missing comma between top-level keys": {`{"a":1 "chain_id":"x"}`, `'"'`},
		"double comma between top-level keys":  {`{"a":1,,"chain_id":"x"}`, `','`},
		"leading comma in the top-level":       {`{,"chain_id":"x"}`, `','`},
	}
	for name, v := range values {
		docs[name] = struct{ doc, bad string }{`{"app_state":` + v.value + `,"chain_id":"x"}`, v.bad}
	}

	for name, tc := range docs {
		t.Run(name, func(t *testing.T) {
			_, err := genutiltypes.ParseChainIDFromGenesis(strings.NewReader(tc.doc))
			require.Error(t, err, "test case is accepted by the SDK parser")

			for _, r := range []io.Reader{strings.NewReader(tc.doc), iotest.OneByteReader(strings.NewReader(tc.doc))} {
				_, err = scanChainID(r)
				require.ErrorContains(t, err, tc.bad)
			}
		})
	}
}

func TestScanChainIDReadError(t *testing.T) {
	boom := errors.New("boom")
	_, err := scanChainID(iotest.ErrReader(boom))
	require.ErrorIs(t, err, boom)

	_, err = scanChainID(iotest.TimeoutReader(strings.NewReader(`{"app_state":"` + strings.Repeat("x", 2<<20) + `"}`)))
	require.ErrorIs(t, err, iotest.ErrTimeout)
}

func TestScanChainIDTruncatedIsUnexpectedEOF(t *testing.T) {
	_, err := scanChainID(strings.NewReader(`{"app_state":{`))
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func writeGenesis(t *testing.T, home, rel, doc string) {
	t.Helper()
	path := filepath.Join(home, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(doc), 0o600))
}

func newServerViper(home string) *viper.Viper {
	v := viper.New()
	v.Set(flags.FlagHome, home)
	v.Set(server.FlagPruning, "default")

	return v
}

func TestReadGenesisChainIDValidates(t *testing.T) {
	home := t.TempDir()
	for name, doc := range map[string]string{
		"blank":    `{"chain_id":"  "}`,
		"too long": fmt.Sprintf(`{"chain_id":%q}`, strings.Repeat("c", 51)),
	} {
		writeGenesis(t, home, name+".json", doc)
		_, err := readGenesisChainID(filepath.Join(home, name+".json"))
		require.Error(t, err, name)
	}

	_, err := readGenesisChainID(filepath.Join(home, "absent.json"))
	require.ErrorIs(t, err, os.ErrNotExist)

	writeGenesis(t, home, "truncated.json", `{"chain_id":"x`)
	_, err = readGenesisChainID(filepath.Join(home, "truncated.json"))
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)

	writeGenesis(t, home, "max.json", fmt.Sprintf(`{"chain_id":%q}`, strings.Repeat("c", 50)))
	got, err := readGenesisChainID(filepath.Join(home, "max.json"))
	require.NoError(t, err)
	require.Len(t, got, 50)
}

func TestWithGenesisChainID(t *testing.T) {
	t.Run("reads the default genesis path", func(t *testing.T) {
		home := t.TempDir()
		writeGenesis(t, home, "config/genesis.json", `{"app_state":`+trickyAppState+`,"chain_id":"devnet-42"}`)
		v := newServerViper(home)
		v.Set("other-key", "other-value")

		opts := withGenesisChainID(v)
		require.Equal(t, "devnet-42", cast.ToString(opts.Get(flags.FlagChainID)))
		require.Equal(t, "other-value", opts.Get("other-key"))
	})

	t.Run("honors genesis_file", func(t *testing.T) {
		home := t.TempDir()
		writeGenesis(t, home, "elsewhere/g.json", `{"chain_id":"custom-genesis"}`)
		v := newServerViper(home)
		v.Set("genesis_file", "elsewhere/g.json")

		require.Equal(t, "custom-genesis", cast.ToString(withGenesisChainID(v).Get(flags.FlagChainID)))
	})

	t.Run("explicit chain-id is kept without reading genesis", func(t *testing.T) {
		home := t.TempDir()
		writeGenesis(t, home, "config/genesis.json", `{"chain_id":"from-genesis"}`)
		v := newServerViper(home)
		v.Set(flags.FlagChainID, "explicit-1")

		require.Same(t, v, withGenesisChainID(v))
	})

	t.Run("unreadable genesis is left to the SDK", func(t *testing.T) {
		v := newServerViper(t.TempDir())
		require.Same(t, v, withGenesisChainID(v))

		home := t.TempDir()
		writeGenesis(t, home, "config/genesis.json", `{"app_state":{}}`)
		v = newServerViper(home)
		require.Same(t, v, withGenesisChainID(v))
	})
}

func TestDefaultBaseappOptionsUseScannedChainID(t *testing.T) {
	home := t.TempDir()
	writeGenesis(t, home, "config/genesis.json", `{"app_state":`+trickyAppState+`,"chain_id":"heimdallv2-137"}`)
	v := newServerViper(home)

	bApp := baseapp.NewBaseApp("test", log.NewNopLogger(), dbm.NewMemDB(), nil,
		server.DefaultBaseappOptions(withGenesisChainID(v))...)
	require.Equal(t, "heimdallv2-137", bApp.ChainID())
}

// syntheticGenesis builds a genesis whose chain_id follows an app_state of roughly size bytes,
// as in the mainnet genesis.
func syntheticGenesis(size int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"app_hash":"","app_state":{"records":[`)
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"data":"0x%064x","tx_hash":"\"q\"","log_index":%d,"ok":true}`, i, i, i)
	}
	b.WriteString(`]},"chain_id":"heimdallv2-137","initial_height":"1"}`)

	return b.Bytes()
}

func BenchmarkGenesisChainID(b *testing.B) {
	doc := syntheticGenesis(64 << 20)

	b.Run("sdk", func(b *testing.B) {
		b.SetBytes(int64(len(doc)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := genutiltypes.ParseChainIDFromGenesis(bytes.NewReader(doc)); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("scan", func(b *testing.B) {
		b.SetBytes(int64(len(doc)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := scanChainID(bytes.NewReader(doc)); err != nil {
				b.Fatal(err)
			}
		}
	})
}
