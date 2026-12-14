package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// ReceiptStoreRequestsTotal counts background L1 receipt requests by lane (vote, speculative)
	// and result (queued, joined, hit, hit_not_final, negative_hit, refused_full, refused_queue,
	// refused_promotion, refused_rate, refused_sender, refused_sender_full, replaced_own,
	// cooldown, demoted, dropped_stale).
	ReceiptStoreRequestsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "receipt_store",
			Name:      "requests_total",
			Help:      "Background L1 receipt requests, labeled by lane and result",
		},
		[]string{"lane", "result"},
	)

	// ReceiptStoreFetchesTotal counts finished background fetches by result (final,
	// final_not_kept, not_final, error) and vote hedge calls (hedge_ok, hedge_error, hedge_cancelled).
	ReceiptStoreFetchesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "receipt_store",
			Name:      "fetches_total",
			Help:      "Finished background L1 receipt fetches, labeled by result",
		},
		[]string{"result"},
	)

	// ReceiptStoreVoteWaitsTotal counts vote-time receipt waits by result (ready, hedged, error,
	// window_closed, final_revoked).
	ReceiptStoreVoteWaitsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "receipt_store",
			Name:      "vote_waits_total",
			Help:      "Vote-time waits on the background L1 receipt store, labeled by result",
		},
		[]string{"result"},
	)
)

func RecordReceiptStoreRequest(lane, result string) {
	ReceiptStoreRequestsTotal.WithLabelValues(lane, result).Inc()
}

func RecordReceiptStoreFetch(result string) {
	ReceiptStoreFetchesTotal.WithLabelValues(result).Inc()
}

func RecordReceiptStoreVoteWait(result string) {
	ReceiptStoreVoteWaitsTotal.WithLabelValues(result).Inc()
}
