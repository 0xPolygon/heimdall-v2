package app

import (
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
)

func uncachedCommitScenario(t *testing.T, purley bool) *nonRpSigScenario {
	t.Helper()
	if purley {
		return signedScenario(t)
	}
	scenario := newNonRpSigScenario(t, nonRpSigHeight)
	previous := helper.GetPurleyHeight()
	t.Cleanup(func() { helper.SetPurleyHeight(previous) })
	helper.SetPurleyHeight(nonRpSigHeight)
	return scenario
}

func prepareScenarioCommit(t *testing.T, scenario *nonRpSigScenario) []byte {
	t.Helper()
	response, err := scenario.app.NewPrepareProposalHandler()(scenario.ctx, &abci.RequestPrepareProposal{
		Height:          nonRpSigHeight,
		MaxTxBytes:      1_000_000,
		LocalLastCommit: abci.ExtendedCommitInfo{Votes: scenario.votes},
	})
	require.NoError(t, err)
	require.NotEmpty(t, response.Txs)
	return response.Txs[0]
}

func TestSignatureCacheMissesPreserveProcessProposal(t *testing.T) {
	for _, purley := range []bool{false, true} {
		name := "before purley"
		if purley {
			name = "from purley"
		}
		t.Run(name, func(t *testing.T) {
			valid := uncachedCommitScenario(t, purley)
			require.Equal(t, abci.ResponseProcessProposal_ACCEPT, valid.processProposal(t, valid.commit(t)))

			invalid := uncachedCommitScenario(t, purley)
			invalid.votes[0].ExtensionSignature[0] ^= 1
			require.Equal(t, abci.ResponseProcessProposal_REJECT, invalid.processProposal(t, invalid.commit(t)))
		})
	}
}

func TestSignatureCacheMissesPreservePrepareProposal(t *testing.T) {
	for _, purley := range []bool{false, true} {
		name := "before purley"
		if purley {
			name = "from purley"
		}
		t.Run(name, func(t *testing.T) {
			valid := uncachedCommitScenario(t, purley)
			require.Equal(t, abci.ResponseProcessProposal_ACCEPT, valid.processProposal(t, prepareScenarioCommit(t, valid)))

			invalid := uncachedCommitScenario(t, purley)
			invalid.votes[0].ExtensionSignature[0] ^= 1
			prepared := prepareScenarioCommit(t, invalid)
			if purley {
				require.Equal(t, abci.ResponseProcessProposal_REJECT, invalid.processProposal(t, prepared))
				return
			}
			var commit abci.ExtendedCommitInfo
			require.NoError(t, commit.Unmarshal(prepared))
			require.True(t, isFilteredPlaceholder(commit.Votes[0]))
			require.Equal(t, abci.ResponseProcessProposal_ACCEPT, invalid.processProposal(t, prepared))
		})
	}
}
