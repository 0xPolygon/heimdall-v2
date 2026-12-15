package peerpolicy

import (
	"fmt"
	"testing"
	"time"

	"github.com/cometbft/cometbft/blocksync"
	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/cometbft/cometbft/types"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

const consensusMaxMsgSize = 1048576

type servingShape struct {
	name     string
	req      servebudget.Request
	payload  uint64
	victimOf string
}

var reactorShapes = []servingShape{
	{"catchup_meta", servebudget.Request{Family: servebudget.Catchup, MaxBytes: 4096}, 0, "catchup"},
	{"last_commit", servebudget.Request{Family: servebudget.Catchup, Format: 1, MaxBytes: consensusMaxMsgSize}, 400, "catchup"},
	{"catchup_vote", servebudget.Request{Family: servebudget.Catchup, Format: 1, MaxBytes: types.MaxBlockSizeBytes}, 400, "catchup"},
	{"catchup_majority", servebudget.Request{Family: servebudget.Catchup, Format: 2, MaxBytes: types.MaxBlockSizeBytes}, 0, "catchup"},
	{"catchup_part", servebudget.Request{Family: servebudget.Catchup, MaxBytes: consensusMaxMsgSize}, 65536, "catchup"},
	{"block", servebudget.Request{Family: servebudget.Block, MaxBytes: blocksync.MaxMsgSize}, 34 << 10, "bulk"},
	{"snapshot", servebudget.Request{Family: servebudget.Snapshot, MaxBytes: 10 * 4e6}, 4096, "bulk"},
	{"chunk", servebudget.Request{Family: servebudget.Chunk, MaxBytes: 16e6}, 10e6, "bulk"},
}

func TestServingRequestShapesStayAdmissible(t *testing.T) {
	for _, family := range []string{"catchup", "bulk"} {
		t.Run(family, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ProtectedIDs = []string{peerB}
			g, now := testGovernor(t, cfg)
			held := 0
			for i := range queuedCatchupPeers {
				held += holdUnflushedShapes(t, g, now, fmt.Sprintf("%040x", 0xa000+i), family)
			}
			require.Positive(t, held)
			for _, wait := range []time.Duration{time.Second, 10 * time.Minute} {
				*now += wait
				for _, id := range []string{peerB, peerA} {
					requireShapesAdmitted(t, g, now, id, family)
				}
			}
			require.Zero(t, testutil.ToFloat64(g.events.WithLabelValues("local_capacity")))
		})
	}
}

func holdUnflushedShapes(t *testing.T, g *Governor, now *time.Duration, id, family string) int {
	t.Helper()
	held := 0
	for height := uint64(1); height <= 4*maxPeerInflight; height++ {
		*now += 5 * time.Millisecond
		for _, shape := range reactorShapes {
			if shape.victimOf != family || shape.payload == 0 {
				continue
			}
			req := shape.req
			req.Height = height
			if l, ok := g.Admit(id, req); ok {
				queue(t, l, shape.payload)
				held++
			}
		}
	}
	return held
}

func requireShapesAdmitted(t *testing.T, g *Governor, now *time.Duration, id, family string) {
	t.Helper()
	for _, shape := range reactorShapes {
		if shape.victimOf != family {
			continue
		}
		*now += 5 * time.Millisecond
		req := shape.req
		req.Height = 1 << 40
		l, ok := g.Admit(id, req)
		require.True(t, ok, "%s must be admitted for %s", shape.name, id)
		if shape.payload > 0 {
			require.True(t, l.Prepare(shape.payload))
		}
		l.Finish(shape.payload > 0)
	}
}
