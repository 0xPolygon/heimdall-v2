package keeper

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// lastRecordID returns the highest ID in a record list, or 0 when the list is empty.
func lastRecordID[R any](ctx context.Context, records collections.Map[uint64, R]) (uint64, error) {
	var last uint64
	err := records.Walk(ctx, new(collections.Range[uint64]).Descending(), func(id uint64, _ R) (bool, error) {
		last = id
		return true, nil
	})

	return last, err
}

// allRecords returns every value of a map in key order.
func allRecords[R any](ctx context.Context, records collections.Map[uint64, R]) ([]R, error) {
	var all []R
	err := records.Walk(ctx, nil, func(_ uint64, record R) (bool, error) {
		all = append(all, record)
		return false, nil
	})

	return all, err
}

// recordsBefore returns up to limit records with ID at or above fromID that were created before
// toTime, in ID order. It returns none until a block later than toTime has been committed: only
// then is the answer complete, and it never changes afterwards, so every node gives Bor the same
// records for the same request.
func recordsBefore[R any](ctx context.Context, records collections.Map[uint64, R], req *types.QueryRecordListWithTimeRequest, recordTime func(R) time.Time) ([]R, error) {
	result := []R{}
	if !sdk.UnwrapSDKContext(ctx).BlockTime().After(req.ToTime) {
		return result, nil
	}

	err := records.Walk(ctx, new(collections.Range[uint64]).StartInclusive(req.FromId), func(_ uint64, record R) (bool, error) {
		if !recordTime(record).Before(req.ToTime) {
			return true, nil
		}
		result = append(result, record)

		return uint64(len(result)) == req.Pagination.Limit, nil
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	return result, nil
}

// getOrDefault returns the stored value, or def when there is none.
func getOrDefault[V any](ctx context.Context, item collections.Item[V], def V) (V, error) {
	value, err := item.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return def, nil
	}

	return value, err
}

// GetNativeStakingParams returns the parameters of Polygon-native staking, or the defaults when
// none are stored.
func (k *Keeper) GetNativeStakingParams(ctx context.Context) (types.Params, error) {
	return getOrDefault(ctx, k.nativeStakingParams, types.DefaultParams())
}

// SetNativeStakingParams stores the parameters of Polygon-native staking after validating them.
// No message changes them yet: a network takes them from its genesis, or the defaults.
func (k *Keeper) SetNativeStakingParams(ctx context.Context, params types.Params) error {
	if err := params.Validate(); err != nil {
		return err
	}

	return k.nativeStakingParams.Set(ctx, params)
}

// recordValidatorStatus creates this block's validator status record: one entry, with its full
// status, for each validator that entered or left the set or whose accepted nonce moved.
// Membership is compared by validator ID, so a signer change is not a status change. The first
// record lists every validator in the set, which gives the staking contract its starting point.
func (k *Keeper) recordValidatorStatus(ctx context.Context, before, after types.ValidatorSet) error {
	last, errLast := lastRecordID(ctx, k.validatorStatusRecords)
	changed, errChanged := k.takeStatusChanges(ctx)
	if err := errors.Join(errLast, errChanged); err != nil {
		return err
	}

	inSet := validatorSetIDs(after)
	addMembershipChanges(changed, validatorSetIDs(before), inSet, last == 0)
	if len(changed) == 0 {
		return nil
	}

	record := types.ValidatorStatusRecord{Id: last + 1, RecordTime: sdk.UnwrapSDKContext(ctx).BlockTime()}
	for _, id := range slices.Sorted(maps.Keys(changed)) {
		// a validator with no stake record has had no Polygon event for Ethereum to accept
		stake, err := k.validatorStakes.Get(ctx, id)
		if err != nil && !errors.Is(err, collections.ErrNotFound) {
			return err
		}

		_, ok := inSet[id]
		record.Validators = append(record.Validators, types.ValidatorStatus{ValidatorId: id, InSet: ok, AcceptedNonce: stake.AcceptedNonce})
	}

	return k.validatorStatusRecords.Set(ctx, record.Id, record)
}

// addMembershipChanges adds the IDs in exactly one of the two sets, and every ID of after for the
// first record.
func addMembershipChanges(changed, before, after map[uint64]struct{}, first bool) {
	for id := range after {
		if _, ok := before[id]; !ok || first {
			changed[id] = struct{}{}
		}
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			changed[id] = struct{}{}
		}
	}
}

// takeStatusChanges returns the validators whose accepted nonce moved in this block, and clears
// the set.
func (k *Keeper) takeStatusChanges(ctx context.Context) (map[uint64]struct{}, error) {
	changed := make(map[uint64]struct{})
	err := k.statusChanges.Walk(ctx, nil, func(id uint64) (bool, error) {
		changed[id] = struct{}{}
		return false, nil
	})

	return changed, errors.Join(err, k.statusChanges.Clear(ctx, nil))
}

func validatorSetIDs(set types.ValidatorSet) map[uint64]struct{} {
	ids := make(map[uint64]struct{}, len(set.Validators))
	for _, validator := range set.Validators {
		ids[validator.ValId] = struct{}{}
	}

	return ids
}

// RecordMilestoneVotes counts a milestone and the validators that voted for it towards the open
// participation period. Once the period's milestones cover enough Bor blocks it is closed into a
// participation report.
func (k *Keeper) RecordMilestoneVotes(ctx context.Context, startBlock, endBlock uint64, supporters map[uint64]struct{}) error {
	period, err := getOrDefault(ctx, k.participationPeriod, types.ParticipationPeriod{StartBlock: startBlock})
	if err != nil {
		return err
	}

	period.EndBlock = endBlock
	period.Milestones++
	period.AddVotes(supporters)

	params, err := k.GetNativeStakingParams(ctx)
	if err != nil {
		return err
	}
	if period.BlocksCovered() < params.ParticipationReportBlocks {
		return k.participationPeriod.Set(ctx, period)
	}

	return k.closeParticipationPeriod(ctx, period)
}

// closeParticipationPeriod turns the period into the next participation report, with one entry
// for each validator in the set now, and opens a new period.
func (k *Keeper) closeParticipationPeriod(ctx context.Context, period types.ParticipationPeriod) error {
	last, err := lastRecordID(ctx, k.participationReports)
	if err != nil {
		return err
	}

	validatorSet, err := k.GetValidatorSet(ctx)
	if err != nil {
		return err
	}
	validators := slices.Clone(validatorSet.Validators)
	slices.SortFunc(validators, func(a, b *types.Validator) int { return cmp.Compare(a.ValId, b.ValId) })

	report := types.ParticipationReport{
		Id:         last + 1,
		RecordTime: sdk.UnwrapSDKContext(ctx).BlockTime(),
		StartBlock: period.StartBlock,
		EndBlock:   period.EndBlock,
		Milestones: period.Milestones,
		Validators: make([]types.Participation, 0, len(validators)),
	}
	voted := period.VotesByValidator()
	for _, validator := range validators {
		stake, err := k.GetValidatorStake(ctx, validator.ValId)
		if err != nil {
			return err
		}

		report.Validators = append(report.Validators, types.Participation{
			ValidatorId:     validator.ValId,
			MilestonesVoted: voted[validator.ValId],
			EthereumStake:   stake.EthereumStake,
			PolygonStake:    stake.PolygonStake,
			InTransit:       stake.InTransit(),
			VotingPower:     validator.VotingPower,
		})
	}

	if err := k.participationReports.Set(ctx, report.Id, report); err != nil {
		return err
	}

	return k.participationPeriod.Remove(ctx)
}
