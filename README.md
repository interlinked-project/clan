# clan

This repository holds two contracts and the Go code around them.

| Folder | What it is |
|--------|------------|
| `src/` (this folder) | **clan**: who the members are, their roles and weights |
| `votes/` | **votes**: counts a secret ballot for any community. See `votes/README.md` |

They stay two separate contracts on the ledger. Votes does not know who the
members are; it asks an electorate contract for each weight (see
`votes/README.md`), and the clan is one such electorate. Another community
can use Votes with its own contract. They live in one repository because
today only the clan uses Votes, and they change together.

Go code: one module, `github.com/interlinked-project/clan`. The clan's code is
in `modules/` and `cmd/`; Votes' client and handler are in `votes/modules/`.

## The clan contract

A clan on the ledger. It is a contract that holds who the members are,
what roles they have, and how much each vote weighs. It has no owner and
no upgrade key held by a person. It changes only by a decision of its own
members, counted by the votes contract.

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
- **Voting.** Members give each item a signed amount (for adds, against takes
  away) out of their weight; see the votes README. A decision about one
  action is one item.
- **Weight.** Every member weighs 1. A decision gives a role (partner, agent
  or operator) and a decision sets what each role weighs (1 to 100). A member
  weighs what their granted role weighs. A role a member declares for
  themself never adds weight. Votes asks the clan for each weight and the total, and
  the clan counts every raise so Votes can refuse ballots that would not
  match the total it counted when the proposal opened.
- **Decisions.** `apply` carries out a passed decision: give or take away a
  role, set what a role weighs, remove a member, change the rule of a kind of
  decision, or put in a new charter. The action must be exactly what members
  voted on, under its own kind (giving the operator role is `rule`; everything
  else is `heavy`), and Votes lets it run once.
- **Records.** One record per member, never a list that grows.

## Starting it

The clan and Votes each need the other's address. Create the clan, create
Votes with the clan as both electorate and executor, then all founders sign
`bind_votes` once.

## Tests

One command runs everything (Votes is built first because the clan's tests
load the real Votes contract):

```
./test.ps1
```

It runs `cargo fmt --check`, builds Votes, runs the Rust tests of both
contracts, then `gofmt`, `go vet` and the Go tests. By hand:

```
cargo build --target wasm32v1-none --release -p votes
cargo test --workspace
go vet ./... && go test ./...
```

## Not built yet

Dissolving the clan, the operator roster for applications, a Go client, and
a page to show and sign proposals.
