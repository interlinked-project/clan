use crate::error::Error;
use crate::storage::{
    Action, Invite, Key, Member, ROLES, ROLE_AGENT, ROLE_OPERATOR, ROLE_PARTNER,
};
use soroban_sdk::xdr::ToXdr;
use soroban_sdk::{
    contract, contractclient, contractimpl, Address, BytesN, Env, Vec,
};

/// What the clan asks of Votes: to mark a passed decision as executed.
#[contractclient(name = "VotesClient")]
#[allow(dead_code)]
pub trait VotesApi {
    fn consume(env: Env, id: u32, payload: BytesN<32>);
}

/// A sponsor may have this many invitations open.
const MAX_INVITES: u32 = 2;
const MIN_FOUNDERS: u32 = 3;
/// Keeps the total weight far from overflowing.
const MAX_BONUS: u32 = 100;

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
fn leave_now(env: &Env, who: &Address, m: &Member) {
    env.storage().persistent().remove(&Key::Member(who.clone()));
    keep(env, &Key::Members, &(number(env, &Key::Members) - 1));
    count_roles(env, m.roles, false);
}

fn change_roles(env: &Env, who: &Address, mut m: Member, roles: u32) {
    count_roles(env, m.roles, false);
    m.roles = roles;
    count_roles(env, roles, true);
    keep(env, &Key::Member(who.clone()), &m);
}

fn weight_of(env: &Env, m: &Member) -> u32 {
    let mut w = 1;
    for bit in ROLES {
        if m.roles & bit != 0 {
            w += number(env, &Key::Bonus(bit));
        }
    }
    w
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
        let key = Key::Invite(invitee);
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
        keep(&env, &key, &Invite { sponsor, at });
        Ok(())
    }

    /// The sponsor takes an invitation back.
    pub fn withdraw(
        env: Env,
        sponsor: Address,
        invitee: Address,
    ) -> Result<(), Error> {
        sponsor.require_auth();
        let key = Key::Invite(invitee);
        let i: Invite = env
            .storage()
            .persistent()
            .get(&key)
            .ok_or(Error::NoInvite)?;
        if i.sponsor != sponsor {
            return Err(Error::NoInvite);
        }
        env.storage().persistent().remove(&key);
        let open = Key::Open(sponsor);
        keep(&env, &open, &(number(&env, &open) - 1));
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
            charter,
        };
        join(&env, &invitee, &m);
        Ok(())
    }

    /// Leaving takes effect at once. Nobody can be held in.
    pub fn leave(env: Env, who: Address) -> Result<(), Error> {
        who.require_auth();
        let m = need(&env, &who)?;
        leave_now(&env, &who, &m);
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
        change_roles(&env, &who, m, roles);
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
        VotesClient::new(&env, &votes)
            .consume(&id, &action_hash(&env, &action));
        match action {
            Action::Nothing => {}
            Action::GrantOperator(who) => {
                let m = need(&env, &who)?;
                let roles = m.roles | ROLE_OPERATOR;
                change_roles(&env, &who, m, roles);
            }
            Action::RevokeOperator(who) => {
                let m = need(&env, &who)?;
                let roles = m.roles & !ROLE_OPERATOR;
                change_roles(&env, &who, m, roles);
            }
            Action::Remove(who) => {
                let m = need(&env, &who)?;
                leave_now(&env, &who, &m);
            }
            Action::SetBonus(role, extra) => {
                if !ROLES.contains(&role) || extra > MAX_BONUS {
                    return Err(Error::BadRole);
                }
                keep(&env, &Key::Bonus(role), &extra);
            }
            Action::Charter(fingerprint) => {
                keep(&env, &Key::Charter, &fingerprint);
                keep(&env, &Key::CharterVersion, &(version(&env) + 1));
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

    /// One, plus what the member's roles add.
    pub fn weight(env: Env, who: Address) -> u32 {
        member(&env, &who).map_or(0, |m| weight_of(&env, &m))
    }

    pub fn total_weight(env: Env) -> u32 {
        let mut total = number(&env, &Key::Members);
        for bit in ROLES {
            total += number(&env, &Key::Holders(bit))
                * number(&env, &Key::Bonus(bit));
        }
        total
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

    /// How many members hold a role.
    pub fn holders(env: Env, role: u32) -> u32 {
        number(&env, &Key::Holders(role))
    }
}
