use soroban_sdk::{contracttype, Address, BytesN, Symbol};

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
    /// The one role a decision of the clan gave this member, or 0. Only
    /// this carries weight; a role a member declares never does.
    pub standing: u32,
    /// The charter version the member signed.
    pub charter: u32,
}

/// Same shape as Votes' threshold and rule, so they pass between the two.
#[contracttype]
#[derive(Clone, Copy, Eq, PartialEq, Debug)]
pub enum Threshold {
    Majority,
    TwoThirds,
    All,
    Order,
}

#[contracttype]
#[derive(Clone, Copy, Eq, PartialEq, Debug)]
pub struct Rule {
    pub threshold: Threshold,
    pub quorum_pct: u32,
    pub min_members: u32,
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
    /// Give a member a role that carries weight. One at a time: a member
    /// who holds one has it taken away first. Operator is ordinary
    /// ("rule"); partner and agent are "heavy".
    GrantRole(u32, Address),
    /// Take the role away (the weight with it).
    RevokeRole(u32, Address),
    /// Remove a member.
    Remove(Address),
    /// What a member who holds the role weighs, from 1 to 100. Until set,
    /// every role weighs 1. A member with no role always weighs 1.
    SetRoleWeight(u32, u32),
    /// The rule (threshold, quorum, minimum) of a kind of decision.
    SetRule(Symbol, Rule),
    /// A new charter: its fingerprint. The version goes up by one.
    Charter(BytesN<32>),
    /// Where the clan's entry record is: the address of a CMS contract that
    /// names its operators and their URLs. It is a pointer only: the clan
    /// keeps no operator list of its own.
    SetEntry(Address),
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
    /// What a role weighs (1 until set).
    RoleWeight(u32),
    /// Number of members whose standing is the role.
    Standing(u32),
    Charter,
    CharterVersion,
    /// The CMS contract that holds the clan's entry record.
    Entry,
    /// Goes up whenever a weight is raised.
    Epoch,
    Member(Address),
    Invite(Address),
    Open(Address),
}
