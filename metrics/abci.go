package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// PreBlockerDuration tracks the time taken by the PreBlocker function.
	PreBlockerDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "pre_blocker_duration_seconds",
			Help:      "Time taken by PreBlocker function in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// BeginBlockerDuration tracks the time taken by the BeginBlocker function.
	BeginBlockerDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "begin_blocker_duration_seconds",
			Help:      "Time taken by BeginBlocker function in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// EndBlockerDuration tracks the time taken by the EndBlocker function.
	EndBlockerDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "end_blocker_duration_seconds",
			Help:      "Time taken by EndBlocker function in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// PrepareProposalDuration tracks the time taken by the PrepareProposal handler.
	PrepareProposalDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "prepare_proposal_duration_seconds",
			Help:      "Time taken by PrepareProposal handler in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// ProcessProposalDuration tracks the time taken by the ProcessProposal handler.
	ProcessProposalDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "process_proposal_duration_seconds",
			Help:      "Time taken by ProcessProposal handler in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// ExtendVoteDuration tracks the time taken by ExtendVote handler.
	ExtendVoteDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "extend_vote_duration_seconds",
			Help:      "Time taken by ExtendVote handler in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// VerifyVoteExtensionDuration tracks the time taken by VerifyVoteExtension handler.
	VerifyVoteExtensionDuration = promauto.NewSummary(
		prometheus.SummaryOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "verify_vote_extension_duration_seconds",
			Help:      "Time taken by VerifyVoteExtension handler in seconds",
			Objectives: map[float64]float64{
				0.50: 0.05,
				0.90: 0.01,
				0.99: 0.001,
			},
		},
	)

	// ExtendVoteBudgetExhaustedTotal counts ExtendVote handler turns where the
	// Zurich budget was exhausted before completion. Labels: phase = "side_tx_loop"
	// (truncated mid-side-tx iteration) or "pre_milestone" (skipped milestone
	// proposition entirely; the proposition is built first, so this only fires
	// when the budget is gone before any work). Read it together with the
	// "post_milestone" elapsed phase, which shows how much of the budget Bor
	// RPC used for the proposition, to tune extendVoteBudget.
	ExtendVoteBudgetExhaustedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "extend_vote_budget_exhausted_total",
			Help:      "Number of ExtendVote turns where the Zurich budget was exhausted before completion, labeled by phase",
		},
		[]string{"phase"},
	)

	// ExtendVoteElapsedSeconds tracks how much wall-clock time had elapsed inside
	// ExtendVote, labeled by the same phase values as ExtendVoteBudgetExhaustedTotal,
	// at the moment each phase's budget check ran (regardless of whether the budget
	// was exhausted). Pairs with that counter as a distribution: the counter says how
	// often the budget is hit, this says how close every turn runs to it, which is
	// what's needed to tune extendVoteBudget against real tail latency.
	ExtendVoteElapsedSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "extend_vote_elapsed_seconds",
			Help:      "Wall-clock time elapsed inside ExtendVote at each budget checkpoint, labeled by phase",
			// Fine steps between 0.1s and 0.5s show the side-tx window (0.25s) and the hard
			// end of a vote with side txs (0.3s) against the commit window (0.5s).
			Buckets: []float64{.005, .01, .025, .05, .1, .15, .2, .25, .3, .35, .4, .5, .8, 1, 2.5, 5, 10},
		},
		[]string{"phase"},
	)

	// MilestoneNoNewHeadersTotal counts ExtendVote turns that skipped milestone
	// proposition generation because Bor had no new header since the last one
	// used (ErrNoNewHeadersFound). This is the direct upstream trigger for the
	// milestone-proposition-generation retry/wait design work.
	MilestoneNoNewHeadersTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "milestone",
			Name:      "no_new_headers_total",
			Help:      "Number of ExtendVote turns that skipped milestone proposition generation because Bor had no new header",
		},
	)

	// MilestoneMajorityFoundTotal counts PreBlocker turns that found a supported
	// milestone proposition, labeled by the voting-power threshold that was met:
	// "two_thirds" (proposition committed) or "one_third" (pending, span rotation
	// deferred). This is the success-side denominator for the majority-search
	// failure counters — without it, failure counts have no rate to be a fraction of.
	MilestoneMajorityFoundTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "milestone",
			Name:      "majority_found_total",
			Help:      "Number of PreBlocker turns that found a supported milestone proposition, labeled by voting-power threshold",
		},
		[]string{"threshold"},
	)

	// CheckpointSignerShortfallTotal counts checkpoints signed by signers that held too little of
	// what Ethereum will count. Such a checkpoint is kept and signed again until they hold enough.
	CheckpointSignerShortfallTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "checkpoint",
			Name:      "signer_shortfall_total",
			Help:      "Number of checkpoints signed by signers that held too little of the stake Ethereum counts",
		},
	)

	// VoteExtensionRejectedTotal counts VerifyVoteExtension turns that rejected a
	// peer's vote extension, labeled by the specific validation failure. A
	// rejected vote extension does not count toward the 2/3 (or 1/3) majority
	// threshold at the next height, making this a direct upstream cause of
	// milestone majority non-convergence.
	VoteExtensionRejectedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "abci",
			Name:      "vote_extension_rejected_total",
			Help:      "Number of VerifyVoteExtension turns that rejected a peer's vote extension, labeled by reason",
		},
		[]string{"reason"},
	)

	// BorRPCCallDuration tracks the latency of individual Bor RPC calls made by
	// heimdall-v2, labeled by method. method must stay a bounded set of
	// wrapper/RPC names — never an endpoint URL, block number, tx hash, or error.
	BorRPCCallDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: Namespace,
			Subsystem: "bor",
			Name:      "rpc_call_duration_seconds",
			Help:      "Latency of Bor RPC calls made by heimdall-v2, labeled by method",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"method"},
	)

	// MilestoneMajorityCommitSuppressedTotal counts PreBlocker turns that found
	// a supported (2/3) milestone proposition that was NOT committed, labeled
	// by why: "validate_failed" (ValidateMilestoneProposition rejected it) or
	// "rio_last_span_same_block" (the Rio guard skipped it because the last
	// span was created in the previous block). Pairs with
	// MilestoneMajorityFoundTotal{threshold="two_thirds"}: without this, a
	// validate-failure storm is indistinguishable from healthy convergence.
	MilestoneMajorityCommitSuppressedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "milestone",
			Name:      "majority_commit_suppressed_total",
			Help:      "Number of PreBlocker turns with a 2/3 majority milestone proposition that was found but not committed, labeled by reason",
		},
		[]string{"reason"},
	)

	// MilestoneGenerationDuration tracks the end-to-end wall-clock time spent
	// inside GenMilestoneProposition, which makes multiple Bor RPC calls
	// (GetBorChainBlock, GetBorChainBlockInfoInBatch). Complements
	// BorRPCCallDuration by showing how much of the ExtendVote budget the
	// milestone-proposition path consumes as a whole, versus the side-tx loop.
	MilestoneGenerationDuration = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: Namespace,
			Subsystem: "milestone",
			Name:      "proposition_generation_duration_seconds",
			Help:      "Wall-clock time spent generating a milestone proposition (GenMilestoneProposition)",
			Buckets:   prometheus.DefBuckets,
		},
	)
)

// RecordABCIHandlerDuration records the time taken for any ABCI handler.
func RecordABCIHandlerDuration(metric prometheus.Summary, start time.Time) {
	duration := time.Since(start)
	metric.Observe(duration.Seconds())
}

// RecordExtendVoteBudgetExhausted increments the budget-exhaustion counter
// for the given phase.
func RecordExtendVoteBudgetExhausted(phase string) {
	ExtendVoteBudgetExhaustedTotal.WithLabelValues(phase).Inc()
}

// RecordExtendVoteElapsed observes the elapsed time since start against the
// given phase's histogram.
func RecordExtendVoteElapsed(phase string, start time.Time) {
	ExtendVoteElapsedSeconds.WithLabelValues(phase).Observe(time.Since(start).Seconds())
}

// RecordMilestoneNoNewHeaders increments the counter for ExtendVote turns
// that skipped milestone proposition generation due to no new Bor header.
func RecordMilestoneNoNewHeaders() {
	MilestoneNoNewHeadersTotal.Inc()
}

// RecordMilestoneMajorityFound increments the majority-found counter for the
// given voting-power threshold ("two_thirds" or "one_third").
func RecordMilestoneMajorityFound(threshold string) {
	MilestoneMajorityFoundTotal.WithLabelValues(threshold).Inc()
}

// RecordCheckpointSignerShortfall increments the checkpoint signer shortfall counter.
func RecordCheckpointSignerShortfall() {
	CheckpointSignerShortfallTotal.Inc()
}

// RecordVoteExtensionRejected increments the vote-extension-rejection counter
// for the given reason.
func RecordVoteExtensionRejected(reason string) {
	VoteExtensionRejectedTotal.WithLabelValues(reason).Inc()
}

// RecordBorRPCCallDuration observes the elapsed time since start against the
// given Bor RPC method's histogram.
func RecordBorRPCCallDuration(method string, start time.Time) {
	BorRPCCallDuration.WithLabelValues(method).Observe(time.Since(start).Seconds())
}

// RecordMilestoneMajorityCommitSuppressed increments the commit-suppressed
// counter for the given reason.
func RecordMilestoneMajorityCommitSuppressed(reason string) {
	MilestoneMajorityCommitSuppressedTotal.WithLabelValues(reason).Inc()
}

// RecordMilestoneGenerationDuration observes the elapsed time since start
// against the milestone-proposition-generation histogram.
func RecordMilestoneGenerationDuration(start time.Time) {
	MilestoneGenerationDuration.Observe(time.Since(start).Seconds())
}
