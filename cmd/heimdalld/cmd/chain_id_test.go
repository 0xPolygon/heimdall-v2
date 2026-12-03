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
	tests := []struct {
		name string
		doc  string
	}{
		{name: "empty", doc: ``},
		{name: "not an object", doc: `["chain_id"]`},
		{name: "missing", doc: `{"app_state":{"chain_id":"nested"}}`},
		{name: "not a string", doc: `{"chain_id":137}`},
		{name: "key without colon", doc: `{"chain_id" "x"}`},
		{name: "non-string key", doc: `{1:"x"}`},
		{name: "truncated in a string", doc: `{"app_state":"abc`},
		{name: "truncated after an escape", doc: `{"app_state":"abc\`},
		{name: "truncated in a container", doc: `{"app_state":{"a":[1,2`},
		{name: "truncated in a scalar", doc: `{"a":123`},
		{name: "truncated in a key", doc: `{"chain_`},
		{name: "truncated in the value", doc: `{"chain_id":"heimdall`},
		{name: "truncated before the value", doc: `{"chain_id":`},
		{name: "truncated after a value", doc: `{"a":"b"`},
		{name: "bad escape in the value", doc: `{"chain_id":"\q"}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := scanChainID(strings.NewReader(tc.doc))
			require.Error(t, err)

			_, err = scanChainID(iotest.OneByteReader(strings.NewReader(tc.doc)))
			require.Error(t, err)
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
