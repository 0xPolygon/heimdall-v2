package util

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
)

func TestNativeStakingLookups(t *testing.T) {
	// Not parallel: points the global helper config and client at a stub.
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	lookups := map[string]struct {
		path  string
		body  string
		fetch func() (uint64, error)
	}{
		"polygon nonce": {
			path:  "/stake/validator-stake/12",
			body:  `{"stake":{"val_id":"12","polygon_nonce":"7"}}`,
			fetch: func() (uint64, error) { return GetPolygonNonce(context.Background(), 12, cdc) },
		},
		"latest milestone end": {
			path:  LatestMilestoneURL,
			body:  `{"milestone":{"start_block":"100","end_block":"7"}}`,
			fetch: func() (uint64, error) { return GetLatestMilestoneEnd(context.Background(), cdc) },
		},
	}

	for name, lookup := range lookups {
		for _, tc := range []struct {
			name    string
			status  int
			body    string
			wantErr bool
			// set when Heimdall's answer itself is the failure
			wantStatus int
		}{
			{name: "answer", status: http.StatusOK, body: lookup.body},
			{name: "query failed", status: http.StatusInternalServerError, body: `{"code":13}`, wantErr: true, wantStatus: http.StatusInternalServerError},
			{name: "malformed body", status: http.StatusOK, body: `{`, wantErr: true},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					require.Equal(t, lookup.path, r.URL.Path)
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				server := *serverconfig.DefaultConfig()
				server.API.Address = srv.URL
				helper.SetTestConfig(helper.CustomAppConfig{Config: server, Custom: helper.GetDefaultHeimdallConfig()})
				prev := helper.Client
				helper.Client = &http.Client{}
				t.Cleanup(func() { helper.Client = prev })

				got, err := lookup.fetch()
				if tc.wantErr {
					require.Error(t, err)
					var statusErr *helper.APIStatusError
					require.Equal(t, tc.wantStatus != 0, errors.As(err, &statusErr))
					require.Zero(t, got)
					return
				}
				require.NoError(t, err)
				require.Equal(t, uint64(7), got)
			})
		}
	}
}
