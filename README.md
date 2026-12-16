# clan

A clan on the ledger. It is a contract that holds who the members are,
what roles they have, and how much each vote weighs. It has no owner and
no upgrade key held by a person. It changes only by a decision of its own
members, counted by the [votes](https://github.com/interlinked-project/votes)
contract.

Status: built and tested on this computer. Not deployed.

## What it does

- **Founding.** At least three founders sign the creating transaction.
  After that the creator has no extra power.
- **Joining.** A member invites an account. The account signs "I accept
  charter version N" and is a member. There is no vote. One member may have
  two invitations open.
- **Leaving.** A member signs "leave" and is out at once. Nobody is held in.
- **Roles.** A member declares *partner* or *agent* for themself. The
  *operator* role is given only by a decision.
- **Weight.** Every member weighs 1. A decision can add extra weight for a
  role (up to 100). Votes asks the clan for each weight and the total.
- **Decisions.** `apply` carries out a passed decision: give or take away
  the operator role, remove a member, set a role's extra weight, or put in a
  new charter. The action must be exactly what members voted on, and Votes
  lets it run once.
- **Records.** One record per member, never a list that grows.

## Starting it

The clan and Votes each need the other's address. Create the clan, create
Votes with the clan as both electorate and executor, then all founders sign
`bind_votes` once.

## Tests

```
cargo build --target wasm32v1-none --release   # in ../votes first
cargo test
```

The tests use the real Votes contract, so build it first.

## Not built yet

Dissolving the clan, the operator roster for applications, a Go client, and
a page to show and sign proposals.
