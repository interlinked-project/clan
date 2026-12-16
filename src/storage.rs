use soroban_sdk::{contracttype, Address, BytesN, Map, Symbol, Vec};

/// What share of the whole electorate's weight the winner needs.
#[contracttype]
#[derive(Clone, Copy, Eq, PartialEq, Debug)]
pub enum Threshold {
    /// More than half.
    Majority,
    /// At least two thirds.
    TwoThirds,
    /// Everyone.
    All,
}

/// The rule of one kind of decision.
#[contracttype]
#[derive(Clone, Copy, Eq, PartialEq, Debug)]
pub struct Rule {
    pub threshold: Threshold,
    /// This share (percent) of the total weight must take part, abstaining
    /// included.
    pub quorum_pct: u32,
    /// At least this many different members must take part, so that one
    /// heavy member cannot decide alone.
    pub min_members: u32,
}

#[contracttype]
#[derive(Clone, Copy, Eq, PartialEq, Debug)]
pub enum Status {
    /// Members may commit and change their ballot.
    Voting,
    /// Members show what they committed.
    Revealing,
    /// The window is over; anyone may finish it.
    Closed,
    Passed,
    Failed,
    /// Executed.
    Used,
}

#[contracttype]
#[derive(Clone, Eq, PartialEq, Debug)]
pub struct Proposal {
    pub kind: Symbol,
    /// Fingerprint of the text members read before they vote.
    pub fingerprint: BytesN<32>,
    /// For each option, the fingerprint of what is executed if it wins.
    pub options: Vec<BytesN<32>>,
    pub proposer: Address,
    /// Who the decision is about, if anyone. They may not vote and are not
    /// counted.
    pub subject: Option<Address>,
    pub opens: u64,
    /// Ballots may be committed and changed until this time.
    pub ends: u64,
    /// Ballots may be revealed from `ends` until this time.
    pub reveal_ends: u64,
    pub rule: Rule,
    /// The weight and the number of members that may vote, counted when the
    /// proposal opened.
    pub total: u32,
    pub heads: u32,
    /// Revealed weight for each option.
    pub tally: Vec<u32>,
    /// Revealed weight that abstained.
    pub abstained: u32,
    /// How many members revealed a ballot, abstaining included.
    pub revealed: u32,
    pub done: bool,
    pub winner: Option<u32>,
    pub passed: bool,
    pub used: bool,
}

/// One member's ballot on one proposal. Only the fingerprint is on the
/// ledger until the member reveals it.
#[contracttype]
#[derive(Clone, Eq, PartialEq, Debug)]
pub struct Ballot {
    pub hash: BytesN<32>,
    /// The member's weight when they first committed.
    pub weight: u32,
    pub revealed: bool,
}

#[contracttype]
#[derive(Clone)]
pub struct Rules {
    pub electorate: Address,
    /// The only address that may mark a passed decision as executed.
    pub executor: Address,
    /// How long ballots may be committed, in seconds.
    pub window: u64,
    /// How long they may be revealed after that, in seconds.
    pub reveal_window: u64,
    /// Below this many members every decision needs everyone.
    pub small: u32,
    pub rules: Map<Symbol, Rule>,
}

#[contracttype]
#[derive(Clone)]
pub enum Key {
    Rules,
    Next,
    Proposal(u32),
    Ballot(u32, Address),
}
