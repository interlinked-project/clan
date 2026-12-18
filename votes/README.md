# Votes

A contract that lets the members of a community decide things together, with
a secret ballot until the voting is over.

It does not know who the members are. The community's own contract says who
may vote and how much each vote weighs. Any community can use it.

## How a vote goes

1. **Propose.** A member opens a proposal: a kind of decision (the community's
   rules say how it is counted), a fingerprint of the text members read, and
   one to sixteen items. Each item has its own fingerprint of what happens if
   it wins. A yes/no vote has one item.
2. **Commit.** Until the voting window ends, each member posts the
   fingerprint of their ballot. Nobody can read it from the fingerprint. A
   member can post a new one to change their mind. The last one counts.
3. **Reveal.** After the window, members show their ballot. A ballot that is
   not shown counts for nothing, not even for the quorum. Someone who has
   left the community can no longer show theirs.
4. **Finish.** When the reveal time is over, anyone asks for the count.

## What a ballot is

A ballot gives each item a **signed amount**, in hundredths of a weight.
A positive amount adds weight to the item; a negative amount takes weight
away. For and against share one budget: together they may not be more than the
member's weight (a member of weight 2 may spend 200). An empty ballot is an
abstention.

An item's **score** is the sum of all amounts on it. The items are put in
order by score, highest first. An item below zero stays in the order, at the
bottom, and is shown as rejected.

| Vote | Ballot |
|------|--------|
| Yes or no | One item. Plus for yes, minus for no |
| Choose one | All the weight on one item |
| Order tasks | Weight spread over the items, some against |

### Ties between items

Equal scores are settled in this order, and the result says which step
settled each place (`settled`: 0 score, 1 weight, 2 the proposer's list):

1. The item that the **heaviest** members gave more. The heaviest members are
   those with the highest weight among everyone who gave a ballot (abstaining
   members do not count). If several have that weight, their amounts are
   added.
2. The item the proposer listed first.

## When a proposal passes

Each kind of decision has its own rule:

| Part | Meaning |
|------|---------|
| Threshold | The first item's score must be more than half, two thirds, or all of the **whole** weight of the members, not only of those who voted. A few cannot decide while others are away. The threshold `Order` asks for none: the result is the order |
| Quorum | This share of the total weight must have taken part, abstaining included |
| Minimum members | At least this many different members must have taken part, so one heavy member cannot decide alone |

Also:

- Below a number of members the community sets (for example 5), every
  decision with a threshold needs everyone, and every decision needs the full
  quorum.
- The person a proposal is about cannot vote on it and is not counted.
- The total weight is counted when the proposal opens. A member's own weight
  is taken when they first commit. To keep the two in step, someone who joined
  after the proposal opened cannot vote on it, and once any weight has been
  raised after it opened, no new ballot can be committed (ballots already
  committed stand). Weights that go down only make the count stricter.
- The rule of a kind of decision is copied into the proposal when it opens.
  The executor can change a rule with `set_rule`; only new proposals use it.

## Doing what was decided

Votes only counts. It does not change anything else. After a proposal passes,
the community's contract (the "executor") asks Votes to mark it as done, once,
and only for the fingerprint of the first item (or, for an order, of the
whole order, `order_hash`) and the kind it was voted on under. That is what stops a different action, or a heavy action voted as an
ordinary one, being carried out under the vote's name.

## What the community's contract must offer

```rust
fn is_member(env: Env, who: Address) -> bool;
fn member_count(env: Env) -> u32;
fn weight(env: Env, who: Address) -> u32;
fn total_weight(env: Env) -> u32;
fn epoch(env: Env) -> u32;      // goes up whenever a weight is raised
fn joined(env: Env, who: Address) -> u64; // the second after joining
```

A weight is a whole number the community sets, for example by role. Votes
never decides a weight.

## The ballot fingerprint

A member's fingerprint is the SHA-256 of the XDR of a list of four values:
the proposal number (`u32`), the member's address, the amounts (a list of
`i32`, one for each item; empty means abstain), and a secret 32-byte salt. `ballot_hash` in this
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
votes against, orders, every tie-break step, spending limits, abstaining,
changing a ballot, hidden ballots, every phase, quorum, the minimum number of
members, a small community, the subject, leavers and doing what was decided
once.

To build the contract:

```
cargo build --release --target wasm32v1-none -p votes
```

## Licence

Apache-2.0. See `LICENSE` in the folder above.
