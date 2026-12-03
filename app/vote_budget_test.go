package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// commitWindow is CometBFT's timeout_commit on Heimdall networks: once 2/3 of the precommits
// are in, a late precommit has about this long to reach the next proposer.
const commitWindow = 500 * time.Millisecond

// mainnetPrecommitLagP99 is the 99th percentile of precommit lag against the commit median on
// mainnet (20k heights, 123ms). A slow validator already pays this before ExtendVote time.
const mainnetPrecommitLagP99 = 125 * time.Millisecond

// TestVoteBudgets_FitTheCommitWindow pins the ExtendVote budgets used when the block has side
// txs. A validator whose side txs are slow must still send its precommit (and the milestone in
// it) inside the commit window, so the hard end plus the normal precommit lag must fit in it.
func TestVoteBudgets_FitTheCommitWindow(t *testing.T) {
	require.LessOrEqual(t, voteWithSideTxsBudget, 300*time.Millisecond, "hard end of a vote with side txs")
	require.LessOrEqual(t, sideTxWindow, 250*time.Millisecond, "side-tx window")
	require.Less(t, voteWithSideTxsBudget+mainnetPrecommitLagP99, commitWindow-50*time.Millisecond,
		"hard end plus normal lag must leave a margin inside the commit window")

	require.Equal(t, extendVoteBudget/2, milestoneWithSideTxsBudget, "the milestone keeps the time it had before the window")
	require.Less(t, milestoneWithSideTxsBudget+sideTxMinSlice+sideTxAfterWindow, extendVoteBudget, "a slow or failed milestone still leaves before the outer budget")
	require.LessOrEqual(t, sideTxWindow+sideTxAfterWindow, voteWithSideTxsBudget, "after-window grace ends by the hard end")
	require.Less(t, voteWithSideTxsBudget, extendVoteBudget, "the hard end is tighter than the outer budget")
}
