use crate::error::Error;
use crate::storage::{
    Action, Invite, Key, Member, Rule, ROLES, ROLE_AGENT, ROLE_OPERATOR,
    ROLE_PARTNER,
};
use soroban_sdk::xdr::ToXdr;
use soroban_sdk::{
    contract, contractclient, contractevent, contractimpl, Address, BytesN,
    Env, Symbol, Vec,
};

/// What the clan asks of Votes: to mark a passed decision as executed.
#[contractclient(name = "VotesClient")]
#[allow(dead_code)]
pub trait VotesApi {
    fn consume(env: Env, id: u32, kind: Symbol, payload: BytesN<32>);
    fn set_rule(env: Env, kind: Symbol, rule: Rule);
}

/// What the ledger tells anyone who listens. The clan keeps no list of
/// members, so a client builds one from these and a bot sends notices from
/// them.
#[contractevent(topics = ["joined"])]
pub struct Joined {
    #[topic]
    pub member: Address,
    pub sponsor: Address,
}

#[contractevent(topics = ["left"])]
pub struct Left {
    #[topic]
    pub member: Address,
    /// True when the clan removed them by a decision.
    pub removed: bool,
}

#[contractevent(topics = ["invited"])]
pub struct Invited {
    #[topic]
    pub invitee: Address,
    pub sponsor: Address,
}

#[contractevent(topics = ["withdrawn"])]
pub struct Withdrawn {
    #[topic]
    pub invitee: Address,
    pub sponsor: Address,
}

#[contractevent(topics = ["roles"])]
pub struct Roles {
    #[topic]
    pub member: Address,
    pub roles: u32,
}

#[contractevent(topics = ["charter"])]
pub struct CharterChanged {
    #[topic]
    pub version: u32,
    pub fingerprint: BytesN<32>,
}

#[contractevent(topics = ["applied"])]
pub struct Applied {
    #[topic]
    pub id: u32,
}

/// A sponsor may have this many invitations open.
const MAX_INVITES: u32 = 2;
const MIN_FOUNDERS: u32 = 3;
/// Keeps the total weight far from overflowing.
/// The most a role may weigh.
const MAX_WEIGHT: u32 = 100;

#[contract]
pub struct Clan;

/// The fingerprint Votes holds for an option: the hash of the action.
pub fn action_hash(env: &Env, action: &Action) -> BytesN<32> {
    env.crypto().sha256(&action.clone().to_xdr(env)).to_bytes()
}

fn keep<
    K: soroban_sdk::IntoVal<Env, soroban_sdk::Val>,
    V: soroban_sdk::IntoVal<Env, soroban_sdk::Val>,
>(
    env: &Env,
    key: &K,
    value: &V,
) {
    env.storage().persistent().set(key, value);
    let max = env.storage().max_ttl();
    env.storage().persistent().extend_ttl(key, max, max);
}

fn number(env: &Env, key: &Key) -> u32 {
    env.storage().persistent().get(key).unwrap_or(0)
}

fn member(env: &Env, who: &Address) -> Option<Member> {
    env.storage().persistent().get(&Key::Member(who.clone()))
}

fn need(env: &Env, who: &Address) -> Result<Member, Error> {
    member(env, who).ok_or(Error::NotMember)
}

/// Adds the member and counts them and their roles.
fn join(env: &Env, who: &Address, m: &Member) {
    keep(env, &Key::Member(who.clone()), m);
    keep(env, &Key::Members, &(number(env, &Key::Members) + 1));
    count_roles(env, m.roles, true);
    Joined {
        member: who.clone(),
        sponsor: m.sponsor.clone(),
    }
    .publish(env);
}

fn count_roles(env: &Env, roles: u32, up: bool) {
    for bit in ROLES {
        if roles & bit != 0 {
            let key = Key::Holders(bit);
            let n = number(env, &key);
            keep(env, &key, &if up { n + 1 } else { n - 1 });
        }
    }
}

/// Removes the member and their count. Their record is gone.
fn leave_now(env: &Env, who: &Address, m: &Member, removed: bool) {
    Left {
        member: who.clone(),
        removed,
    }
    .publish(env);
    env.storage().persistent().remove(&Key::Member(who.clone()));
    keep(env, &Key::Members, &(number(env, &Key::Members) - 1));
    count_roles(env, m.roles, false);
    if m.standing != 0 {
        let key = Key::Standing(m.standing);
        keep(env, &key, &(number(env, &key) - 1));
    }
}

fn role_weight(env: &Env, role: u32) -> u32 {
    env.storage()
        .persistent()
        .get(&Key::RoleWeight(role))
        .unwrap_or(1)
}

fn set_standing(env: &Env, who: &Address, mut m: Member, role: u32) {
    if m.standing != 0 {
        let key = Key::Standing(m.standing);
        keep(env, &key, &(number(env, &key) - 1));
    }
    m.standing = role;
    if role != 0 {
        let key = Key::Standing(role);
        keep(env, &key, &(number(env, &key) + 1));
    }
    keep(env, &Key::Member(who.clone()), &m);
}

fn change_roles(env: &Env, who: &Address, mut m: Member, roles: u32) {
    count_roles(env, m.roles, false);
    m.roles = roles;
    count_roles(env, roles, true);
    keep(env, &Key::Member(who.clone()), &m);
    Roles {
        member: who.clone(),
        roles,
    }
    .publish(env);
}

/// What the role the clan gave the member weighs; 1 with no such role.
/// Roles a member declares for themself never add weight.
fn weight_of(env: &Env, m: &Member) -> u32 {
    if m.standing != 0 {
        role_weight(env, m.standing)
    } else {
        1
    }
}

fn raise_epoch(env: &Env) {
    keep(env, &Key::Epoch, &(number(env, &Key::Epoch) + 1));
}

/// The kind of decision an action must be voted on under. Giving the
/// operator role is ordinary; everything that changes who is in, what
/// weighs or what binds everyone is heavy.
fn kind_of(env: &Env, action: &Action) -> Symbol {
    match action {
        Action::GrantRole(role, _) if *role == ROLE_OPERATOR => {
            Symbol::new(env, "rule")
        }
        _ => Symbol::new(env, "heavy"),
    }
}

fn version(env: &Env) -> u32 {
    number(env, &Key::CharterVersion)
}

#[contractimpl]
impl Clan {
    /// The founders sign the creating transaction. At least three, each
    /// once. After this the creator has no extra power: the clan changes
    /// only by its own members' decisions.
    pub fn __constructor(
        env: Env,
        founders: Vec<Address>,
        charter: BytesN<32>,
    ) -> Result<(), Error> {
        if founders.len() < MIN_FOUNDERS {
            return Err(Error::BadFounders);
        }
        let now = env.ledger().timestamp();
        for (i, f) in founders.iter().enumerate() {
            f.require_auth();
            if member(&env, &f).is_some() {
                return Err(Error::BadFounders);
            }
            let _ = i;
            let m = Member {
                sponsor: f.clone(),
                since: now,
                roles: 0,
                standing: 0,
                charter: 1,
            };
            join(&env, &f, &m);
        }
        keep(&env, &Key::Founders, &founders);
        keep(&env, &Key::Charter, &charter);
        keep(&env, &Key::CharterVersion, &1u32);
        Ok(())
    }

    /// Names the Votes contract, once. All founders sign, because Votes
    /// and the clan each need the other's address to be created.
    pub fn bind_votes(env: Env, votes: Address) -> Result<(), Error> {
        if env.storage().persistent().has(&Key::Votes) {
            return Err(Error::Binding);
        }
        let founders: Vec<Address> =
            env.storage().persistent().get(&Key::Founders).unwrap();
        for f in founders.iter() {
            f.require_auth();
        }
        keep(&env, &Key::Votes, &votes);
        Ok(())
    }

    /// A member invites an account. No vote: the sponsor vouches.
    pub fn invite(
        env: Env,
        sponsor: Address,
        invitee: Address,
    ) -> Result<(), Error> {
        sponsor.require_auth();
        need(&env, &sponsor)?;
        if member(&env, &invitee).is_some() {
            return Err(Error::AlreadyMember);
        }
        let key = Key::Invite(invitee.clone());
        if env.storage().persistent().has(&key) {
            return Err(Error::InviteOpen);
        }
        let open = Key::Open(sponsor.clone());
        let n = number(&env, &open);
        if n >= MAX_INVITES {
            return Err(Error::TooManyInvites);
        }
        keep(&env, &open, &(n + 1));
        let at = env.ledger().timestamp();
        keep(
            &env,
            &key,
            &Invite {
                sponsor: sponsor.clone(),
                at,
            },
        );
        Invited { invitee, sponsor }.publish(&env);
        Ok(())
    }

    /// The sponsor takes an invitation back.
    pub fn withdraw(
        env: Env,
        sponsor: Address,
        invitee: Address,
    ) -> Result<(), Error> {
        sponsor.require_auth();
        let key = Key::Invite(invitee.clone());
        let i: Invite = env
            .storage()
            .persistent()
            .get(&key)
            .ok_or(Error::NoInvite)?;
        if i.sponsor != sponsor {
            return Err(Error::NoInvite);
        }
        env.storage().persistent().remove(&key);
        let open = Key::Open(sponsor.clone());
        keep(&env, &open, &(number(&env, &open) - 1));
        Withdrawn { invitee, sponsor }.publish(&env);
        Ok(())
    }

    /// The invitee signs "I accept charter version N" and is a member.
    pub fn accept(
        env: Env,
        invitee: Address,
        charter: u32,
    ) -> Result<(), Error> {
        invitee.require_auth();
        if member(&env, &invitee).is_some() {
            return Err(Error::AlreadyMember);
        }
        let key = Key::Invite(invitee.clone());
        let i: Invite = env
            .storage()
            .persistent()
            .get(&key)
            .ok_or(Error::NoInvite)?;
        if charter != version(&env) {
            return Err(Error::WrongCharter);
        }
        if member(&env, &i.sponsor).is_none() {
            return Err(Error::SponsorGone);
        }
        env.storage().persistent().remove(&key);
        let open = Key::Open(i.sponsor.clone());
        keep(&env, &open, &(number(&env, &open) - 1));
        let m = Member {
            sponsor: i.sponsor,
            since: env.ledger().timestamp(),
            roles: 0,
            standing: 0,
            charter,
        };
        join(&env, &invitee, &m);
        Ok(())
    }

    /// Leaving takes effect at once. Nobody can be held in.
    pub fn leave(env: Env, who: Address) -> Result<(), Error> {
        who.require_auth();
        let m = need(&env, &who)?;
        leave_now(&env, &who, &m, false);
        Ok(())
    }

    /// A member proves, to someone off the ledger, that they hold their
    /// account: they sign a call to this with the fingerprint of a file they
    /// publish, and the operator that asked only simulates it, never sends
    /// it. It changes nothing, so signing it, or sending it by someone else,
    /// does no harm. The fingerprint is part of what is signed.
    pub fn prove(
        env: Env,
        who: Address,
        what: BytesN<32>,
    ) -> Result<(), Error> {
        who.require_auth();
        let _ = what;
        need(&env, &who)?;
        Ok(())
    }

    /// A member says what they do: partner or agent. The operator role is
    /// given only by a decision.
    pub fn declare(env: Env, who: Address, role: u32) -> Result<(), Error> {
        who.require_auth();
        if role != ROLE_PARTNER && role != ROLE_AGENT {
            return Err(Error::BadRole);
        }
        let m = need(&env, &who)?;
        let roles = m.roles | role;
        change_roles(&env, &who, m, roles);
        Ok(())
    }

    /// A member stops doing a role they declared, or the operator role.
    pub fn drop_role(env: Env, who: Address, role: u32) -> Result<(), Error> {
        who.require_auth();
        if !ROLES.contains(&role) {
            return Err(Error::BadRole);
        }
        let m = need(&env, &who)?;
        let roles = m.roles & !role;
        let lose = m.standing == role;
        change_roles(&env, &who, m.clone(), roles);
        if lose {
            // read again: change_roles saved the new roles
            let m = need(&env, &who)?;
            set_standing(&env, &who, m, 0);
        }
        Ok(())
    }

    /// Carries out a passed decision. Anyone may call it: the action must
    /// be exactly what the members voted for, and Votes lets it through
    /// only once.
    pub fn apply(env: Env, id: u32, action: Action) -> Result<(), Error> {
        let votes: Address = env
            .storage()
            .persistent()
            .get(&Key::Votes)
            .ok_or(Error::Binding)?;
        if action == Action::Nothing {
            // The "no" option: there is nothing to carry out.
            return Ok(());
        }
        let kind = kind_of(&env, &action);
        let hash = action_hash(&env, &action);
        let client = VotesClient::new(&env, &votes);
        client.consume(&id, &kind, &hash);
        Applied { id }.publish(&env);
        match action {
            Action::Nothing => {}
            Action::GrantRole(role, who) => {
                if !ROLES.contains(&role) {
                    return Err(Error::BadRole);
                }
                let m = need(&env, &who)?;
                if m.standing != 0 {
                    return Err(Error::HasStanding);
                }
                if role_weight(&env, role) > 1 {
                    raise_epoch(&env);
                }
                let roles = m.roles | role;
                change_roles(&env, &who, m, roles);
                let m = need(&env, &who)?;
                set_standing(&env, &who, m, role);
            }
            Action::RevokeRole(role, who) => {
                let m = need(&env, &who)?;
                if m.standing != role || role == 0 {
                    return Err(Error::NoStanding);
                }
                // an operator role exists only by decision: it goes too
                let roles = if role == ROLE_OPERATOR {
                    m.roles & !role
                } else {
                    m.roles
                };
                change_roles(&env, &who, m, roles);
                let m = need(&env, &who)?;
                set_standing(&env, &who, m, 0);
            }
            Action::Remove(who) => {
                let m = need(&env, &who)?;
                leave_now(&env, &who, &m, true);
            }
            Action::SetRoleWeight(role, weight) => {
                if !ROLES.contains(&role) || !(1..=MAX_WEIGHT).contains(&weight)
                {
                    return Err(Error::BadRole);
                }
                if weight > role_weight(&env, role) {
                    raise_epoch(&env);
                }
                keep(&env, &Key::RoleWeight(role), &weight);
            }
            Action::SetRule(kind, rule) => client.set_rule(&kind, &rule),
            Action::SetEntry(entry) => keep(&env, &Key::Entry, &entry),
            Action::Charter(fingerprint) => {
                keep(&env, &Key::Charter, &fingerprint);
                keep(&env, &Key::CharterVersion, &(version(&env) + 1));
                CharterChanged {
                    version: version(&env),
                    fingerprint,
                }
                .publish(&env);
            }
        }
        Ok(())
    }

    // What Votes asks, and what anyone may read.

    pub fn is_member(env: Env, who: Address) -> bool {
        member(&env, &who).is_some()
    }

    pub fn member_count(env: Env) -> u32 {
        number(&env, &Key::Members)
    }

    /// What the role the clan gave the member weighs; 1 without one.
    pub fn weight(env: Env, who: Address) -> u32 {
        member(&env, &who).map_or(0, |m| weight_of(&env, &m))
    }

    /// Every member weighs 1, and a member whose role the clan set a
    /// weight for weighs that instead.
    pub fn total_weight(env: Env) -> u32 {
        let mut total = number(&env, &Key::Members);
        for role in ROLES {
            total += number(&env, &Key::Standing(role))
                * (role_weight(&env, role) - 1);
        }
        total
    }

    /// What a member who holds the role weighs (1 until the clan sets it).
    pub fn role_weight(env: Env, role: u32) -> u32 {
        role_weight(&env, role)
    }

    /// Goes up whenever a weight is raised. Votes uses it to refuse new
    /// ballots on a proposal opened before the raise.
    pub fn epoch(env: Env) -> u32 {
        number(&env, &Key::Epoch)
    }

    /// The first second after the member joined (0 if not a member).
    pub fn joined(env: Env, who: Address) -> u64 {
        member(&env, &who).map_or(0, |m| m.since + 1)
    }

    pub fn member(env: Env, who: Address) -> Option<Member> {
        member(&env, &who)
    }

    pub fn charter(env: Env) -> (u32, BytesN<32>) {
        (
            version(&env),
            env.storage().persistent().get(&Key::Charter).unwrap(),
        )
    }

    pub fn votes(env: Env) -> Option<Address> {
        env.storage().persistent().get(&Key::Votes)
    }

    /// The CMS contract that holds the clan's entry record (its operators
    /// and their URLs), or none until a decision names it. Only a heavy
    /// decision changes it: see `Action::SetEntry`.
    pub fn entry(env: Env) -> Option<Address> {
        env.storage().persistent().get(&Key::Entry)
    }

    /// How many members hold a role.
    pub fn holders(env: Env, role: u32) -> u32 {
        number(&env, &Key::Holders(role))
    }
}
