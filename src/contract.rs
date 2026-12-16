use crate::error::Error;
use crate::storage::{Ballot, Key, Proposal, Rule, Rules, Status, Threshold};
use soroban_sdk::xdr::ToXdr;
use soroban_sdk::{contract, contractclient, contractimpl, Address, BytesN, Env, Symbol, Vec};

/// Who may vote and how much their vote weighs. The community's contract
/// answers this; Votes holds no list and no weight of its own.
#[contractclient(name = "ElectorateClient")]
pub trait Electorate {
    fn is_member(env: Env, who: Address) -> bool;
    fn member_count(env: Env) -> u32;
    fn weight(env: Env, who: Address) -> u32;
    fn total_weight(env: Env) -> u32;
}

/// A ballot that abstains.
pub const ABSTAIN: u32 = u32::MAX;
const MAX_OPTIONS: u32 = 8;

#[contract]
pub struct Votes;

/// What a member commits: the proposal, the member, the choice and a secret
/// salt, so that no one can copy another's fingerprint or guess a choice.
pub fn ballot_hash(
    env: &Env,
    id: u32,
    member: &Address,
    option: u32,
    salt: &BytesN<32>,
) -> BytesN<32> {
    let bytes = (id, member.clone(), option, salt.clone()).to_xdr(env);
    env.crypto().sha256(&bytes).to_bytes()
}

fn rules(env: &Env) -> Rules {
    env.storage().persistent().get(&Key::Rules).unwrap()
}

fn load(env: &Env, id: u32) -> Result<Proposal, Error> {
    env.storage()
        .persistent()
        .get(&Key::Proposal(id))
        .ok_or(Error::NotFound)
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

fn status_of(env: &Env, p: &Proposal) -> Status {
    let now = env.ledger().timestamp();
    if p.used {
        Status::Used
    } else if p.done {
        if p.passed {
            Status::Passed
        } else {
            Status::Failed
        }
    } else if now < p.ends {
        Status::Voting
    } else if now < p.reveal_ends {
        Status::Revealing
    } else {
        Status::Closed
    }
}

/// Does the winner's weight meet the threshold of the whole weight?
fn reaches(win: u32, total: u32, t: Threshold) -> bool {
    let (w, t_) = (win as u64, total as u64);
    match t {
        Threshold::Majority => w * 2 > t_,
        Threshold::TwoThirds => w * 3 >= t_ * 2,
        Threshold::All => w == t_,
    }
}

#[contractimpl]
impl Votes {
    /// `electorate` says who may vote and with what weight. `executor`
    /// alone marks a passed decision as executed. `window` and
    /// `reveal_window` are in seconds. Below `small` members every decision
    /// needs everyone. `rules` holds the rule of each kind of decision.
    pub fn __constructor(
        env: Env,
        electorate: Address,
        executor: Address,
        window: u64,
        reveal_window: u64,
        small: u32,
        rules: soroban_sdk::Map<Symbol, Rule>,
    ) {
        let r = Rules {
            electorate,
            executor,
            window,
            reveal_window,
            small,
            rules,
        };
        env.storage().persistent().set(&Key::Rules, &r);
        env.storage().persistent().set(&Key::Next, &0u32);
    }

    /// Opens a proposal and returns its number. `options` holds, for each
    /// choice, the fingerprint of what executing it does; a plain yes/no
    /// proposal has two. The proposer must be a member.
    pub fn propose(
        env: Env,
        proposer: Address,
        kind: Symbol,
        fingerprint: BytesN<32>,
        options: Vec<BytesN<32>>,
        subject: Option<Address>,
    ) -> Result<u32, Error> {
        proposer.require_auth();
        let r = rules(&env);
        let people = ElectorateClient::new(&env, &r.electorate);
        if !people.is_member(&proposer) {
            return Err(Error::NotMember);
        }
        if options.len() < 2 || options.len() > MAX_OPTIONS {
            return Err(Error::BadProposal);
        }
        let mut rule = r.rules.get(kind.clone()).ok_or(Error::UnknownKind)?;
        let count = people.member_count();
        if count < r.small {
            rule.threshold = Threshold::All;
        }
        let (mut total, mut heads) = (people.total_weight(), count);
        if let Some(s) = &subject {
            if people.is_member(s) {
                total -= people.weight(s);
                heads -= 1;
            }
        }
        if total == 0 || heads == 0 {
            return Err(Error::BadProposal);
        }
        let now = env.ledger().timestamp();
        let id: u32 = env.storage().persistent().get(&Key::Next).unwrap();
        env.storage().persistent().set(&Key::Next, &(id + 1));
        let mut tally = Vec::new(&env);
        for _ in 0..options.len() {
            tally.push_back(0u32);
        }
        keep(
            &env,
            &Key::Proposal(id),
            &Proposal {
                kind,
                fingerprint,
                options,
                proposer,
                subject,
                opens: now,
                ends: now + r.window,
                reveal_ends: now + r.window + r.reveal_window,
                rule,
                total,
                heads,
                tally,
                abstained: 0,
                revealed: 0,
                done: false,
                winner: None,
                passed: false,
                used: false,
            },
        );
        Ok(id)
    }

    /// Commits a ballot: the fingerprint of (proposal, member, option, salt).
    /// It may be replaced until the voting window ends. Nobody can read the
    /// choice from it.
    pub fn commit(env: Env, member: Address, id: u32, hash: BytesN<32>) -> Result<(), Error> {
        member.require_auth();
        let r = rules(&env);
        let people = ElectorateClient::new(&env, &r.electorate);
        if !people.is_member(&member) {
            return Err(Error::NotMember);
        }
        let p = load(&env, id)?;
        if status_of(&env, &p) != Status::Voting {
            return Err(Error::WrongPhase);
        }
        if p.subject.as_ref() == Some(&member) {
            return Err(Error::Conflict);
        }
        let key = Key::Ballot(id, member.clone());
        let weight = match env.storage().persistent().get::<_, Ballot>(&key) {
            Some(old) => old.weight,
            None => {
                let w = people.weight(&member);
                if w == 0 {
                    return Err(Error::NoWeight);
                }
                w
            }
        };
        keep(
            &env,
            &key,
            &Ballot {
                hash,
                weight,
                revealed: false,
            },
        );
        Ok(())
    }

    /// Shows what was committed, once the voting window has ended. A ballot
    /// that is not shown counts for nothing. Only members count: someone who
    /// has left cannot reveal.
    pub fn reveal(
        env: Env,
        member: Address,
        id: u32,
        option: u32,
        salt: BytesN<32>,
    ) -> Result<(), Error> {
        member.require_auth();
        let r = rules(&env);
        if !ElectorateClient::new(&env, &r.electorate).is_member(&member) {
            return Err(Error::NotMember);
        }
        let mut p = load(&env, id)?;
        if status_of(&env, &p) != Status::Revealing {
            return Err(Error::WrongPhase);
        }
        let key = Key::Ballot(id, member.clone());
        let mut ballot: Ballot = env
            .storage()
            .persistent()
            .get(&key)
            .ok_or(Error::NoBallot)?;
        if ballot.revealed {
            return Err(Error::AlreadyRevealed);
        }
        if option != ABSTAIN && option >= p.options.len() {
            return Err(Error::BadReveal);
        }
        if ballot_hash(&env, id, &member, option, &salt) != ballot.hash {
            return Err(Error::BadReveal);
        }
        ballot.revealed = true;
        keep(&env, &key, &ballot);
        if option == ABSTAIN {
            p.abstained += ballot.weight;
        } else {
            let now = p.tally.get_unchecked(option);
            p.tally.set(option, now + ballot.weight);
        }
        p.revealed += 1;
        keep(&env, &Key::Proposal(id), &p);
        Ok(())
    }

    /// Counts the ballots once the reveal window is over. Anyone may.
    pub fn finish(env: Env, id: u32) -> Result<Status, Error> {
        let mut p = load(&env, id)?;
        match status_of(&env, &p) {
            Status::Closed => {}
            Status::Voting | Status::Revealing => return Err(Error::WrongPhase),
            done => return Ok(done),
        }
        let mut taking_part = p.abstained as u64;
        let (mut best, mut best_at, mut tie) = (0u32, 0u32, false);
        for (i, w) in p.tally.iter().enumerate() {
            taking_part += w as u64;
            if w > best {
                (best, best_at, tie) = (w, i as u32, false);
            } else if w == best && w > 0 {
                tie = true;
            }
        }
        let enough = taking_part * 100 >= (p.total as u64) * (p.rule.quorum_pct as u64)
            && p.revealed >= p.rule.min_members;
        p.done = true;
        if enough && !tie && best > 0 && reaches(best, p.total, p.rule.threshold) {
            p.passed = true;
            p.winner = Some(best_at);
        }
        keep(&env, &Key::Proposal(id), &p);
        Ok(status_of(&env, &p))
    }

    /// Marks a passed decision as executed, once, for exactly the winning
    /// option's fingerprint. Only the executor may.
    pub fn consume(env: Env, id: u32, payload: BytesN<32>) -> Result<(), Error> {
        let r = rules(&env);
        r.executor.require_auth();
        let mut p = load(&env, id)?;
        if p.used {
            return Err(Error::AlreadyUsed);
        }
        let Some(winner) = p.winner else {
            return Err(Error::NotPassed);
        };
        if !p.passed {
            return Err(Error::NotPassed);
        }
        if p.options.get_unchecked(winner) != payload {
            return Err(Error::PayloadMismatch);
        }
        p.used = true;
        keep(&env, &Key::Proposal(id), &p);
        Ok(())
    }

    pub fn status(env: Env, id: u32) -> Result<Status, Error> {
        Ok(status_of(&env, &load(&env, id)?))
    }

    pub fn proposal(env: Env, id: u32) -> Result<Proposal, Error> {
        load(&env, id)
    }

    /// A member's committed fingerprint, if they have committed.
    pub fn ballot_of(env: Env, id: u32, member: Address) -> Option<BytesN<32>> {
        let b: Option<Ballot> = env.storage().persistent().get(&Key::Ballot(id, member));
        b.map(|b| b.hash)
    }
}
