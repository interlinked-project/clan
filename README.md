# Votes

A contract that lets the members of a community decide things together, with
a secret ballot until the voting is over.

It does not know who the members are. The community's own contract says who
may vote and how much each vote weighs. Any community can use it.

## How a vote goes

1. **Propose.** A member opens a proposal: a kind of decision (the community's
   rules say how it is counted), a fingerprint of the text members read, and
   two to eight options. Each option has its own fingerprint of what happens
   if it wins. A yes/no vote has two options.
2. **Commit.** Until the voting window ends, each member posts the
   fingerprint of their ballot. Nobody can read a choice from it. A member can
   post a new one to change their mind. The last one counts.
3. **Reveal.** After the window, members show what they chose. A ballot that
   is not shown counts for nothing, not even for the quorum. Someone who has
   left the community can no longer show theirs.
4. **Finish.** When the reveal time is over, anyone asks for the count.

A member may abstain. An abstention counts toward the quorum, for no option.

## When a proposal passes

Each kind of decision has its own rule:

| Part | Meaning |
|------|---------|
| Threshold | The winning option needs more than half, two thirds, or all of the **whole** weight of the members, not only of those who voted. A few cannot decide while others are away |
| Quorum | This share of the total weight must have taken part, abstaining included |
| Minimum members | At least this many different members must have taken part, so one heavy member cannot decide alone |

Also:

- A tie does not pass.
- Below a number of members the community sets (for example 5), every
  decision needs everyone.
- The person a proposal is about cannot vote on it and is not counted.
- Weights are counted when the proposal opens. A member's weight is taken when
  they first commit.

## Doing what was decided

Votes only counts. It does not change anything else. After a proposal passes,
the community's contract (the "executor") asks Votes to mark it as done, once,
and only for the fingerprint of the winning option. That is what stops a
different action being carried out under the vote's name.

## What the community's contract must offer

```rust
fn is_member(env: Env, who: Address) -> bool;
fn member_count(env: Env) -> u32;
fn weight(env: Env, who: Address) -> u32;
fn total_weight(env: Env) -> u32;
```

A weight is a whole number the community sets, for example by role. Votes
never decides a weight.

## The ballot fingerprint

A member's fingerprint is the SHA-256 of the XDR of a list of four values:
the proposal number (`u32`), the member's address, the option (`u32`, where
`4294967295` means abstain), and a secret 32-byte salt. `ballot_hash` in this
crate does it.

**Keep the salt on your own device until you reveal.** If you send it to a
server before the reveal, the secrecy is gone.

## What it does not do

- **The secret ends at the reveal.** After it, every vote is public. A vote
  that stays secret for good (zero knowledge) is not built.
- A member can still be forced to show their vote.
- Nobody checks that the text of a proposal matches its fingerprint. The page
  that shows it has to be one you trust, or one you can compare with another.
- The community's contract, a Go client and a page are separate pieces.

## Try it

```
cargo test
```

The tests run against a pretend community with weights. They cover weights,
abstaining, changing a ballot, hidden choices, every phase, quorum, the
minimum number of members, ties, a small community, the subject, leavers and
doing what was decided once.

To build the contract:

```
cargo build --release --target wasm32v1-none
```

## Licence

Apache-2.0. See `LICENSE`.
