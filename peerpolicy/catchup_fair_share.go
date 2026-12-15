package peerpolicy

import (
	"time"

	"github.com/cometbft/cometbft/p2p/servebudget"
)

const fairShareTick = time.Second

type fairShare struct {
	tick             int64
	active, previous uint64
}

func (f *fairShare) roll(tick int64) {
	if tick == f.tick {
		return
	}
	f.previous = 0
	if tick == f.tick+1 {
		f.previous = f.active
	}
	f.active, f.tick = 0, tick
}

func (g *Governor) fairShared(id string, family servebudget.Family) bool {
	return family == servebudget.Catchup && !g.protected[id]
}

func (g *Governor) shareCatchup(p *peerState, family servebudget.Family, now time.Duration) {
	if !g.fairShared(p.id, family) {
		return
	}
	tick := int64(now / fairShareTick)
	g.catchupShare.roll(tick)
	if p.catchupTick != tick {
		p.catchupTick = tick
		g.catchupShare.active++
	}
	peers := max(g.catchupShare.active, g.catchupShare.previous)
	pool := &g.pools[1]
	p.catchupWork.available(now)
	p.catchupBytes.available(now)
	p.catchupWork.rate = min(float64(g.cfg.PeerRequestsPerSecond), pool.familyWork[0].rate/peersPerPool, pool.familyWork[0].rate/float64(peers))
	p.catchupWork.capacity = max(1, p.catchupWork.rate)
	p.catchupWork.tokens = min(p.catchupWork.tokens, p.catchupWork.capacity)
	p.catchupBytes.rate = min(float64(g.cfg.PeerBytesPerSecond), pool.bytes.rate/peersPerPool, pool.bytes.rate/float64(peers))
}
