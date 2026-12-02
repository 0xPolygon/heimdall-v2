# Polygon-native staking

From the native staking fork, POL can be staked on Polygon as well as on Ethereum. This page says
what Heimdall does for that, where the code is, and what a node operator has to set.

A validator's voting power is the whole POL of:

```text
stake on Ethereum + stake on Polygon + POL migrating to Polygon that has not landed there yet
```

Heimdall reads the first from Ethereum, as before, and the other two from the Polygon staking
contract's events in Bor blocks that a milestone has made final.

## The fork

`helper.IsNativeStaking(height)` gates every change. The height is `nativeStakingHeight` in
`helper/config.go`: 0 on mainnet, Mumbai and Amoy, which means not scheduled. Before the height
nothing new is read or written, and the new message types are refused.

Bor has its own fork block. Bor forks first: from its fork it asks Heimdall for the two record
lists below on every block, and Heimdall answers with no records until its own fork.

Two contract addresses sit next to the height, as constants and not chain parameters:
`GetPolygonStakingAddress()` (Polygon) and `GetEventsHubAddress()` (Ethereum).

A local or devnet node (`cl_environment = local`) reads these from its environment:

| Variable | Meaning |
|---|---|
| `HEIMDALL_NATIVE_STAKING_HEIGHT` | Fork height. Unset or 0: no fork. |
| `HEIMDALL_POLYGON_STAKING_ADDRESS` | Polygon staking contract. Default: the address the contract has on every network. |
| `HEIMDALL_EVENTS_HUB_ADDRESS` | Ethereum's EventsHub. Unset: no migrations are read. |
| `HEIMDALL_LEGACY_ROOT_CHAIN` | `true` when the devnet's RootChain is not upgraded: the bridge submits no stake list. |

Every validator of a network must run with the same values.

## What Heimdall keeps (x/stake)

- `ValidatorStake` per validator, in wei: Ethereum stake, Polygon stake, POL migrated and landed,
  the Polygon nonce, and what a signed and an accepted stake list reflect. A validator with no
  record gets one derived from its voting power the first time it is needed.
- `ValidatorStatusRecord`s: one per Heimdall block in which a validator's status changed (in the
  set or not, and the Polygon nonce Ethereum has accepted for it).
- `ParticipationReport`s: per period, how many milestones each validator voted for, with its
  stake on both sides.
- A Polygon stake list per block in which it changed (see "Checkpoints").

Record IDs start at 1 and have no gaps. Bor delivers the records to the Polygon contracts and
stops at a gap.

## Staking events from Polygon

Four side-transaction messages relay the staking contract's events: `MsgPolygonValidatorRegister`,
`MsgPolygonStakeUpdate`, `MsgPolygonSignerUpdate` and `MsgPolygonValidatorExit`.

- A validator votes YES when its own Bor has the event exactly as relayed, in a block at or below
  the last milestone's end, and the event is the validator's next one by Polygon nonce.
- The post-handler decides what the event changes. An event that makes no sense for the validator
  (for example an exit of a validator registered on Ethereum) is consumed without effect, so later
  events are never blocked.
- A validator registered on Polygon joins the set when there is room (`max_validators`). Its exit
  and its signer changes take effect once a signed checkpoint carries a stake list that reflects
  them.

## Migrations from Ethereum

A migration is one Ethereum transaction with a `StakeUpdate` and, beside it, a `StakeMigrated` or
`ValidatorMigrated` event from EventsHub for the same validator and nonce. `MsgStakeMigration`
relays the pair. `MsgStakeUpdate` is refused for an update with a migration beside it, and
`MsgStakeMigration` for one without, so migrated POL cannot drop out of the voting power as if it
had been unbonded.

## Checkpoints

From the fork a checkpoint's signed bytes are the six fields of `MsgCheckpoint` followed by the
hash of the Polygon stake list as of the block before the checkpoint transaction (224 bytes).
`MsgCheckpoint` itself is unchanged.

- Ethereum weighs a checkpoint's signatures with its own ledger and the list of the checkpoint it
  accepted last. Heimdall finishes a checkpoint only when its signers hold more than two thirds
  of that. One that falls short is proposed again (metric `CheckpointSignerShortfallTotal`).
- Every signed checkpoint is kept with its signed bytes, list and signatures until an ack.
- Until Ethereum has accepted the first checkpoint signed since the fork, a checkpoint waits for
  its ack and can be replaced after `checkpoint_buffer_time`, as before.
- After that, checkpoints are **signed ahead**: a new one continues the last signed one without
  waiting for its ack. At most 16 wait. None is replaced. The buffer holds the oldest. The
  proposer changes when a checkpoint is signed. An ack accepts the oldest only.
- When the oldest waiting checkpoint is past `checkpoint_buffer_time`, the current proposer sends
  `MsgCpResign`. Validators sign the same bytes again and the new signatures add to the stored
  ones. No new checkpoint is signed while the oldest is overdue.

## Queries

| REST | Returns |
|---|---|
| `/stake/validator-status/time?from_id=&to_time=` | Status records, for Bor. |
| `/stake/participation-reports/time?from_id=&to_time=` | Participation reports, for Bor. |
| `/stake/validator-stake/{id}` | A validator's stake record. |
| `/checkpoints/signed` | Signed checkpoints not yet accepted, oldest first, and the accepted stake list. |

## Bridge

- A listener reads the staking contract's logs from Bor up to the last milestone's end, and a
  task relays each event once the validator's earlier Polygon nonces are applied.
- The Ethereum `StakeUpdate` task sends `MsgStakeMigration` when the transaction has a migration
  event for the update.
- A checkpoint is submitted with its signed bytes followed by the accepted stake list, the empty
  list until Ethereum has accepted one.
- When checkpoints are signed ahead, the proposer's bridge proposes after the last signed one,
  the current proposer submits the oldest waiting checkpoint after each ack, and asks for it to be
  signed again when it is overdue.
- After its checkpoint is accepted, the proposer's bridge calls `bridgePolygonRewards()` on the
  StakeManager.

## Where the code is

| Part | Files |
|---|---|
| Fork gate, addresses | `helper/config.go` |
| Stake records, voting power | `x/stake/keeper/native_staking.go`, `x/stake/types/native_staking.go` |
| Status records, reports | `x/stake/keeper/records.go` |
| Polygon events | `x/stake/keeper/polygon_side.go`, `polygon_post.go`, `polygon_admission.go` |
| Migrations | `x/stake/keeper/migration.go`, `helper/call_native_staking.go` |
| Stake list | `x/stake/keeper/stake_list.go`, `x/stake/types/stake_list.go` |
| Checkpoint signing | `x/checkpoint/keeper/native_staking.go`, `queue.go`, `resign.go`, `app/abci.go` |
| Bridge | `bridge/listener/polygon_staking.go`, `bridge/processor/stake_polygon.go`, `checkpoint_native_staking.go`, `checkpoint_ahead.go` |
