use soroban_sdk::contracterror;

#[contracterror]
#[derive(Copy, Clone, Eq, PartialEq, Debug)]
pub enum Error {
    /// No proposal by that number.
    NotFound = 0,
    /// The address is not in the electorate.
    NotMember = 1,
    /// The kind of proposal has no rule.
    UnknownKind = 2,
    /// Not the right phase for this.
    WrongPhase = 3,
    /// A member may not vote on a proposal about themself.
    Conflict = 4,
    /// The member has nothing committed.
    NoBallot = 5,
    /// The option and salt do not match what was committed.
    BadReveal = 6,
    /// This ballot was revealed already.
    AlreadyRevealed = 7,
    /// The proposal has not passed.
    NotPassed = 8,
    /// What is executed is not what members voted on.
    PayloadMismatch = 9,
    /// The decision was executed already.
    AlreadyUsed = 10,
    /// Nobody could vote, or no options, or too many.
    BadProposal = 11,
    /// The member's weight is zero.
    NoWeight = 12,
    /// The member joined after the proposal opened.
    Late = 13,
    /// A weight was raised after the proposal opened.
    Changed = 14,
    /// The decision was voted on as another kind.
    WrongKind = 15,
    /// The amounts add up to more than the member's weight.
    OverBudget = 16,
    /// The finish is too soon: voting must last at least the rule's window.
    BadTime = 17,
}
