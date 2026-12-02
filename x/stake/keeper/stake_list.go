package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// buildStakeList builds the Polygon stake list from the current state. It names each validator in
// Heimdall's records that is registered on Polygon, or that has POL staked with it there, in
// transit, or migrated there before. It does not name a validator that has exited, one whose
// exit this list reflects, or one registered on Polygon that Heimdall has not admitted: Ethereum
// would count its stake while it cannot sign.
func (k *Keeper) buildStakeList(ctx context.Context) (types.StakeList, error) {
	stakes, err := k.GetValidatorStakes(ctx)
	if err != nil {
		return types.StakeList{}, err
	}

	var list types.StakeList
	for _, stake := range stakes {
		if reflected := reflectedNonce(stake); reflected != 0 {
			list.Nonces = append(list.Nonces, types.ReflectedNonce{ValId: stake.ValId, Nonce: reflected})
		}

		entry, err := k.namedEntry(ctx, stake)
		if err != nil {
			return types.StakeList{}, err
		}
		if entry != nil {
			list.Entries = append(list.Entries, *entry)
		}
	}

	return list, nil
}

// namedEntry returns the validator's entry, or nil when the list does not name it. Most records
// that are not named are ruled out without reading the validator.
func (k *Keeper) namedEntry(ctx context.Context, stake types.ValidatorStake) (*types.StakeListEntry, error) {
	if !mayBeNamed(stake) {
		return nil, nil //nolint:nilnil // not named is not an error
	}

	validator, err := k.validatorOf(ctx, stake.ValId)
	if err != nil || validator == nil || validator.EndEpoch != 0 {
		return nil, err
	}

	entry := stakeListEntry(stake, *validator)

	return &entry, nil
}

// validatorOf returns the validator's current record, or nil when it has none: an ID the staking
// contract knows and Heimdall does not, or a validator still waiting for admission.
func (k *Keeper) validatorOf(ctx context.Context, valID uint64) (*types.Validator, error) {
	signer, err := k.signer.Get(ctx, valID)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return nil, nil //nolint:nilnil // no record is not an error
		}
		return nil, err
	}

	validator, err := k.GetValidatorInfo(ctx, signer)
	if err != nil {
		return nil, err
	}

	return &validator, nil
}

// exitReflected reports whether a list built now drops the validator for a held exit. A migrated
// validator stays named until a signed list has given its signer: Ethereum must stop using its
// own records for the validator before the list can drop it.
func exitReflected(stake types.ValidatorStake) bool {
	return stake.PendingExitNonce != 0 && (stake.Registration != types.Registration_REGISTRATION_MIGRATED || stake.SignerListed)
}

// reflectedNonce is the Polygon nonce of the validator's latest event that a list built now
// reflects: its last applied event, or the one before a held exit the list cannot reflect yet.
func reflectedNonce(stake types.ValidatorStake) uint64 {
	if stake.PendingExitNonce != 0 && !exitReflected(stake) {
		return stake.PendingExitNonce - 1
	}

	return stake.PolygonNonce
}

// mayBeNamed reports whether the stake record alone allows the list to name the validator. The
// list then names it if it has a validator record and has not exited on Ethereum.
func mayBeNamed(stake types.ValidatorStake) bool {
	if stake.Exited || exitReflected(stake) {
		return false
	}

	return stake.OnPolygon() || stake.PolygonStake.IsPositive() || stake.Migrated.IsPositive()
}

// stakeListEntry gives the signer of a validator registered on Polygon. A held signer change is
// reflected: the list gives the new key, while the old one keeps signing until the checkpoint
// that carries this list is signed.
func stakeListEntry(stake types.ValidatorStake, validator types.Validator) types.StakeListEntry {
	entry := types.StakeListEntry{
		ValidatorId: stake.ValId,
		Stake:       stake.PolygonStake.Add(stake.InTransit()),
		Migrated:    stake.Migrated,
	}
	if !stake.OnPolygon() {
		return entry
	}

	entry.Signer = validator.Signer
	if len(stake.PendingSignerPubKey) != 0 {
		entry.Signer = types.SignerAddress(stake.PendingSignerPubKey)
	}

	return entry
}

// snapshotStakeList stores the Polygon stake list as of the end of this block when it differs
// from the last one stored, and drops the lists no checkpoint can refer to any more.
//
// A checkpoint transaction in block H carries the hash of the list as of the end of block H-1:
// validators compute it in ExtendVote(H) from committed state, and PreBlocker(H+1) must find the
// same list. So the list that held at the end of the previous block is always kept.
func (k *Keeper) snapshotStakeList(ctx context.Context) error {
	height := uint64(sdk.UnwrapSDKContext(ctx).BlockHeight())

	list, errBuild := k.buildStakeList(ctx)
	previous, errPrevious := k.StakeListAt(ctx, height)
	if err := errors.Join(errBuild, errPrevious); err != nil {
		return err
	}

	var errSet error
	if !list.SameAs(previous) {
		list.FromHeight = height
		errSet = k.stakeLists.Set(ctx, height, list)
	}

	return errors.Join(errSet, k.stakeLists.Clear(ctx, new(collections.Range[uint64]).EndExclusive(previous.FromHeight)))
}

// GetStakeLists returns the stored Polygon stake lists, oldest first.
func (k *Keeper) GetStakeLists(ctx context.Context) ([]types.StakeList, error) {
	return allRecords(ctx, k.stakeLists)
}

// StakeListAt returns the Polygon stake list as of the end of the block at height: the newest
// stored list that holds from that height or an earlier one. With none stored, nothing has been
// staked on Polygon and the list is empty.
func (k *Keeper) StakeListAt(ctx context.Context, height uint64) (types.StakeList, error) {
	var list types.StakeList
	err := k.stakeLists.Walk(ctx, new(collections.Range[uint64]).EndInclusive(height).Descending(), func(_ uint64, stored types.StakeList) (bool, error) {
		list = stored
		return true, nil
	})

	return list, err
}

// CheckpointWeights returns, per signer, the stake Ethereum counts when it checks a checkpoint's
// signatures, as Heimdall knows it. Before Ethereum has accepted a checkpoint that carries a
// Polygon stake list (accepted is nil) it counts its own ledger alone. After that it counts, for each validator,
// its ledger stake plus its record of POL migrated off it, minus the migrated POL the accepted
// list says Heimdall had recorded, plus the list's stake outside Ethereum. A validator registered
// on Polygon, and a migrated one whose signer a list has given, counts only while the list names
// it. A validator that exited on Ethereum counts for nothing.
func (k *Keeper) CheckpointWeights(ctx context.Context, accepted *types.StakeList) ([]types.SignerWeight, error) {
	usesList := accepted != nil

	var weights []types.SignerWeight
	err := k.signer.Walk(ctx, nil, func(valID uint64, signer string) (bool, error) {
		validator, errValidator := k.GetValidatorInfo(ctx, signer)
		stake, errStake := k.GetValidatorStake(ctx, valID)
		if err := errors.Join(errValidator, errStake); err != nil {
			return true, err
		}

		weight := types.SignerWeight{Signer: validator.Signer, Weight: ledgerWeight(stake, validator, usesList)}
		if usesList && validator.EndEpoch == 0 {
			weight = withStakeList(weight, stake, *accepted)
		}
		if weight.Weight.IsPositive() {
			weights = append(weights, weight)
		}

		return false, nil
	})

	return weights, err
}

// withStakeList adds what the accepted list holds for a validator to what Ethereum's records
// count for it.
func withStakeList(weight types.SignerWeight, stake types.ValidatorStake, accepted types.StakeList) types.SignerWeight {
	entry, named := accepted.Entry(stake.ValId)
	if !named {
		if countsOnlyWhileNamed(stake) {
			weight.Weight = math.ZeroInt()
		}
		return weight
	}

	weight.Weight = math.MaxInt(weight.Weight.Sub(entry.Migrated), math.ZeroInt()).Add(entry.Stake)
	if entry.Signer != "" {
		weight.Signer = entry.Signer
	}

	return weight
}

// ledgerWeight is what Ethereum's own records count for the validator: nothing for one that
// exited there or never registered there, its ledger stake before the list is in use, and with
// the list also the POL that Ethereum has recorded as migrated off it.
func ledgerWeight(stake types.ValidatorStake, validator types.Validator, usesList bool) math.Int {
	if validator.EndEpoch != 0 || stake.Registration == types.Registration_REGISTRATION_POLYGON {
		return math.ZeroInt()
	}
	if !usesList {
		return stake.EthereumStake
	}

	return stake.EthereumStake.Add(stake.Migrated)
}

func countsOnlyWhileNamed(stake types.ValidatorStake) bool {
	return stake.Registration == types.Registration_REGISTRATION_POLYGON || stake.SignerListed
}

// ApplySignedStakeList applies what a checkpoint that carries the list makes effective once it is
// signed: the exits and signer changes of validators registered on Polygon that the list
// reflects. They were held until now so that Ethereum, which checks this checkpoint against the
// list before it, still finds the leaving validator and the old key among its signers.
func (k *Keeper) ApplySignedStakeList(ctx context.Context, list types.StakeList) error {
	for _, valID := range list.ValidatorIDs() {
		stake, err := k.GetValidatorStake(ctx, valID)
		if err == nil {
			entry, named := list.Entry(valID)
			err = k.applyReflected(ctx, &stake, list.ReflectedNonce(valID), named && entry.Signer != "")
		}
		if err != nil {
			return err
		}
	}

	return nil
}

// applyReflected leaves alone a validator with nothing held that the list reflects, which is
// most of them at most checkpoints.
func (k *Keeper) applyReflected(ctx context.Context, stake *types.ValidatorStake, reflected uint64, signerGiven bool) error {
	before := *stake

	var errSigner error
	switch {
	case stake.PendingExitNonce != 0 && reflected >= stake.PendingExitNonce:
		stake.Exited, stake.PendingExitNonce = true, 0
		stake.PendingSignerPubKey, stake.PendingSignerNonce = nil, 0
	case stake.PendingSignerNonce != 0 && reflected >= stake.PendingSignerNonce:
		errSigner = k.changeSigner(ctx, stake.ValId, stake.PendingSignerPubKey)
		stake.PendingSignerPubKey, stake.PendingSignerNonce = nil, 0
	}
	if stake.Registration == types.Registration_REGISTRATION_MIGRATED && signerGiven {
		stake.SignerListed = true
	}

	if stake.Equal(before) {
		return nil
	}

	return errors.Join(errSigner, k.SetValidatorStake(ctx, *stake), k.refreshVotingPower(ctx, *stake))
}

// changeSigner moves the validator to a new signer key. A key that has been taken since the
// change was read is dropped, and the validator keeps its key.
func (k *Keeper) changeSigner(ctx context.Context, valID uint64, pubKey []byte) error {
	newSigner := types.SignerAddress(pubKey)

	oldSigner, errSigner := k.signer.Get(ctx, valID)
	inUse, errInUse := k.validators.Has(ctx, newSigner)
	if err := errors.Join(errSigner, errInUse); err != nil {
		return err
	}
	if inUse {
		k.Logger(ctx).Error("Dropping a Polygon signer change to a key now in use", hmTypes.LogKeyValidatorID, valID)
		return nil
	}

	return k.UpdateSigner(ctx, newSigner, pubKey, oldSigner)
}

// AcceptStakeList records that Ethereum has accepted a checkpoint that carries the list: each
// validator's accepted nonce moves up to what the list reflects, which Bor reports to the staking
// contract in the next validator status record.
func (k *Keeper) AcceptStakeList(ctx context.Context, list types.StakeList) error {
	for _, reflected := range list.Nonces {
		stake, err := k.GetValidatorStake(ctx, reflected.ValId)
		if err == nil && reflected.Nonce > stake.AcceptedNonce {
			stake.AcceptedNonce = reflected.Nonce
			err = errors.Join(k.SetValidatorStake(ctx, stake), k.statusChanges.Set(ctx, stake.ValId))
		}
		if err != nil {
			return err
		}
	}

	return nil
}
