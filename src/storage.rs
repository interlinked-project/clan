use soroban_sdk::{contracttype, Address, BytesN};

/// A member sells through an application they own.
pub const ROLE_PARTNER: u32 = 1;
/// A member brings clients.
pub const ROLE_AGENT: u32 = 2;
/// A member runs servers. Given only by a decision of the clan.
pub const ROLE_OPERATOR: u32 = 4;
/// Every role, one bit each.
pub const ROLES: [u32; 3] = [ROLE_PARTNER, ROLE_AGENT, ROLE_OPERATOR];

/// One membership: one record for each member, never a list.
#[contracttype]
#[derive(Clone, Eq, PartialEq, Debug)]
pub struct Member {
    pub sponsor: Address,
    pub since: u64,
    pub roles: u32,
    /// The charter version the member signed.
    pub charter: u32,
}

#[contracttype]
#[derive(Clone, Eq, PartialEq, Debug)]
pub struct Invite {
    pub sponsor: Address,
    pub at: u64,
}

/// What a passed decision does. Its hash is the fingerprint of an option
/// in Votes, so only what members voted on can be executed.
#[contracttype]
#[derive(Clone, Eq, PartialEq, Debug)]
pub enum Action {
    /// A yes/no proposal's "no": does nothing.
    Nothing,
    /// Give the operator role to a member.
    GrantOperator(Address),
    /// Take it away.
    RevokeOperator(Address),
    /// Remove a member.
    Remove(Address),
    /// Extra weight a role adds to a member's vote (role bit, extra).
    SetBonus(u32, u32),
    /// A new charter: its fingerprint. The version goes up by one.
    Charter(BytesN<32>),
}

#[contracttype]
#[derive(Clone)]
pub enum Key {
    /// The founders sign this once to name the voting contract.
    Votes,
    Founders,
    Members,
    /// Number of members holding a role bit.
    Holders(u32),
    Bonus(u32),
    Charter,
    CharterVersion,
    Member(Address),
    Invite(Address),
    Open(Address),
}
