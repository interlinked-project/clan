use crate::error::Error;
use crate::storage::{Ballot, Key, Proposal, Rule, Rules, Status, Threshold};
use soroban_sdk::xdr::ToXdr;
use soroban_sdk::{
    contract, contractclient, contractevent, contractimpl, Address, BytesN,
    Env, Symbol, Vec,
};

/// Who may vote and how much their vote weighs. The community's contract
/// answers this; Votes holds no list and no weight of its own.
#[contractclient(name = "ElectorateClient")]
pub trait Electorate {
    fn is_member(env: Env, who: Address) -> bool;
    fn member_count(env: Env) -> u32;
    fn weight(env: Env, who: Address) -> u32;
    fn total_weight(env: Env) -> u32;
    /// Goes up whenever any weight is raised.
    fn epoch(env: Env) -> u32;
    /// The first second after the member joined. A proposal opened at or
    /// after that second counts them.
    fn joined(env: Env, who: Address) -> u64;
}

/// Amounts are in hundredths of a weight, so a member of weight 2 may
/// spend 200 in all, for or against.
pub const SCALE: i64 = 100;
const MAX_ITEMS: u32 = 16;

/// What the ledger tells anyone who listens. Operators turn these into the
/// notices a bot sends.
#[contractevent(topics = ["proposed"])]
pub struct Proposed {
    #[topic]
    pub id: u32,
    pub kind: Symbol,
    pub opens: u64,
    pub ends: u64,
    pub reveal_ends: u64,
}

/// A member sealed a ballot (or replaced it). Only the fingerprint is
/// public; the amounts follow at the reveal.
#[contractevent(topics = ["committed"])]
pub struct Committed {
    #[topic]
    pub id: u32,
    #[topic]
    pub member: Address,
    pub hash: BytesN<32>,
}

/// A member showed a ballot. An empty list is an abstention. Anyone can
/// list the revealed ballots of a proposal from these events.
#[contractevent(topics = ["revealed"])]
pub struct Revealed {
    #[topic]
    pub id: u32,
    #[topic]
    pub member: Address,
    pub amounts: Vec<i32>,
}

/// The count is done: whether it passed.
#[contractevent(topics = ["counted"])]
pub struct Counted {
    #[topic]
    pub id: u32,
    pub passed: bool,
}

/// A passed decision was carried out.
#[contractevent(topics = ["executed"])]
pub struct Executed {
    #[topic]
    pub id: u32,
}

#[contract]
pub struct Votes;

/// What a member commits: the proposal, the member, the amounts given to
/// each item and a secret salt, so that no one can copy another's
/// fingerprint or guess a ballot. An empty list is an abstention.
pub fn ballot_hash(
    env: &Env,
    id: u32,
    member: &Address,
    amounts: &Vec<i32>,
    salt: &BytesN<32>,
) -> BytesN<32> {
    let bytes = (id, member.clone(), amounts.clone(), salt.clone()).to_xdr(env);
    env.crypto().sha256(&bytes).to_bytes()
}

/// The fingerprint of a final order: what an executor passes to `consume`
/// for a decision whose result is an order.
pub fn order_hash(env: &Env, order: &Vec<u32>) -> BytesN<32> {
    env.crypto().sha256(&order.clone().to_xdr(env)).to_bytes()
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
    } else if now < p.opens {
        Status::Scheduled
    } else if now < p.ends {
        Status::Voting
    } else if now < p.reveal_ends {
        Status::Revealing
    } else {
        Status::Closed
    }
}

/// Does the score meet the threshold of the whole weight?
fn reaches(score: i64, total: u32, t: Threshold) -> bool {
    let whole = total as i64 * SCALE;
    match t {
        Threshold::Majority => score * 2 > whole,
        Threshold::TwoThirds => score * 3 >= whole * 2,
        Threshold::All => score >= whole,
        Threshold::Order => true,
    }
}

/// Is item `a` placed above item `b`? And how was it settled: 0 by score,
/// 1 by what the heaviest members gave, 2 by the proposer's list.
fn above(p: &Proposal, a: u32, b: u32) -> (bool, u32) {
    let (sa, sb) = (p.scores.get_unchecked(a), p.scores.get_unchecked(b));
    if sa != sb {
        return (sa > sb, 0);
    }
    let (ta, tb) =
        (p.top_scores.get_unchecked(a), p.top_scores.get_unchecked(b));
    if ta != tb {
        return (ta > tb, 1);
    }
    (a < b, 2)
}

/// Puts the items in order, and says how each place was settled.
fn arrange(env: &Env, p: &mut Proposal) {
    let mut order: Vec<u32> = Vec::new(env);
    for item in 0..p.options.len() {
        let mut at = order.len();
        while at > 0 && above(p, item, order.get_unchecked(at - 1)).0 {
            at -= 1;
        }
        order.insert(at, item);
    }
    let mut settled: Vec<u32> = Vec::new(env);
    for place in 0..order.len() {
        if place == 0 {
            settled.push_back(0);
        } else {
            let (a, b) =
                (order.get_unchecked(place - 1), order.get_unchecked(place));
            settled.push_back(above(p, a, b).1);
        }
    }
    p.order = order;
    p.settled = settled;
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
    /// item, the fingerprint of what happens if it wins. A plain yes/no
    /// proposal has one item: a member for it gives it weight, a member
    /// against it takes weight away. The proposer must be a member.
    /// `opens` is when voting opens and may be in the past. `ends` is when
    /// it finishes: at least the rule's window after the later of now and
    /// `opens`. Revealing lasts `reveal_window` after that.
    #[allow(clippy::too_many_arguments)]
    pub fn propose(
        env: Env,
        proposer: Address,
        kind: Symbol,
        fingerprint: BytesN<32>,
        options: Vec<BytesN<32>>,
        subject: Option<Address>,
        opens: u64,
        ends: u64,
    ) -> Result<u32, Error> {
        proposer.require_auth();
        let r = rules(&env);
        let people = ElectorateClient::new(&env, &r.electorate);
        if !people.is_member(&proposer) {
            return Err(Error::NotMember);
        }
        if options.is_empty() || options.len() > MAX_ITEMS {
            return Err(Error::BadProposal);
        }
        let mut rule = r.rules.get(kind.clone()).ok_or(Error::UnknownKind)?;
        let count = people.member_count();
        if count < r.small {
            if rule.threshold != Threshold::Order {
                rule.threshold = Threshold::All;
            }
            rule.quorum_pct = 100;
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
        if ends < opens.max(now).saturating_add(r.window) {
            return Err(Error::BadTime);
        }
        let reveal_ends = ends.saturating_add(r.reveal_window);
        let id: u32 = env.storage().persistent().get(&Key::Next).unwrap();
        env.storage().persistent().set(&Key::Next, &(id + 1));
        let mut zeros: Vec<i64> = Vec::new(&env);
        for _ in 0..options.len() {
            zeros.push_back(0);
        }
        keep(
            &env,
            &Key::Proposal(id),
            &Proposal {
                kind: kind.clone(),
                fingerprint,
                options,
                proposer,
                subject,
                opens,
                made: now,
                ends,
                reveal_ends,
                rule,
                epoch: people.epoch(),
                total,
                heads,
                scores: zeros.clone(),
                top_weight: 0,
                top_scores: zeros,
                taking_part: 0,
                revealed: 0,
                done: false,
                order: Vec::new(&env),
                settled: Vec::new(&env),
                passed: false,
                used: false,
            },
        );
        Proposed {
            id,
            kind,
            opens,
            ends,
            reveal_ends,
        }
        .publish(&env);
        Ok(id)
    }

    /// Commits a ballot: the fingerprint of (proposal, member, amounts,
    /// salt). It may be replaced until the voting window ends. Nobody can
    /// read the amounts from it.
    pub fn commit(
        env: Env,
        member: Address,
        id: u32,
        hash: BytesN<32>,
    ) -> Result<(), Error> {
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
        // The total was counted when the proposal was made. Someone who
        // joined later, or a weight raised since, is not in that total.
        if people.joined(&member) > p.made {
            return Err(Error::Late);
        }
        if people.epoch() != p.epoch {
            return Err(Error::Changed);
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
                hash: hash.clone(),
                weight,
                revealed: false,
            },
        );
        Committed { id, member, hash }.publish(&env);
        Ok(())
    }

    /// Shows what was committed, once the voting window has ended. `amounts`
    /// has one number for each item, in hundredths of a weight: positive
    /// adds to the item, negative takes away. For and against together may
    /// not be more than the member's weight. An empty list abstains. A
    /// ballot that is not shown counts for nothing. Only members count:
    /// someone who has left cannot reveal.
    pub fn reveal(
        env: Env,
        member: Address,
        id: u32,
        amounts: Vec<i32>,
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
        if ballot_hash(&env, id, &member, &amounts, &salt) != ballot.hash {
            return Err(Error::BadReveal);
        }
        let abstain = amounts.is_empty();
        if !abstain {
            if amounts.len() != p.options.len() {
                return Err(Error::BadReveal);
            }
            let spent: i64 = amounts.iter().map(|a| (a as i64).abs()).sum();
            if spent > ballot.weight as i64 * SCALE {
                return Err(Error::OverBudget);
            }
        }
        ballot.revealed = true;
        keep(&env, &key, &ballot);
        if !abstain {
            if ballot.weight > p.top_weight {
                p.top_weight = ballot.weight;
                for i in 0..amounts.len() {
                    p.top_scores.set(i, amounts.get_unchecked(i) as i64);
                }
            } else if ballot.weight == p.top_weight {
                for i in 0..amounts.len() {
                    let now = p.top_scores.get_unchecked(i);
                    p.top_scores.set(i, now + amounts.get_unchecked(i) as i64);
                }
            }
            for i in 0..amounts.len() {
                let now = p.scores.get_unchecked(i);
                p.scores.set(i, now + amounts.get_unchecked(i) as i64);
            }
        }
        p.taking_part += ballot.weight;
        p.revealed += 1;
        keep(&env, &Key::Proposal(id), &p);
        Revealed {
            id,
            member,
            amounts,
        }
        .publish(&env);
        Ok(())
    }

    /// Counts the ballots once the reveal window is over. Anyone may. The
    /// items are put in order. A decision passes when enough members took
    /// part and, unless the rule asks only for an order, the first item's
    /// score reaches the threshold of the whole weight.
    pub fn finish(env: Env, id: u32) -> Result<Status, Error> {
        let mut p = load(&env, id)?;
        match status_of(&env, &p) {
            Status::Closed => {}
            Status::Voting | Status::Revealing => {
                return Err(Error::WrongPhase)
            }
            done => return Ok(done),
        }
        arrange(&env, &mut p);
        let enough = (p.taking_part as u64) * 100
            >= (p.total as u64) * (p.rule.quorum_pct as u64)
            && p.revealed >= p.rule.min_members;
        p.done = true;
        if enough {
            let first = p.scores.get_unchecked(p.order.get_unchecked(0));
            p.passed = p.rule.threshold == Threshold::Order
                || (first > 0 && reaches(first, p.total, p.rule.threshold));
        }
        keep(&env, &Key::Proposal(id), &p);
        Counted {
            id,
            passed: p.passed,
        }
        .publish(&env);
        Ok(status_of(&env, &p))
    }

    /// Marks a passed decision as executed, once. For a decision with a
    /// threshold, `payload` must be the first item's fingerprint; for one
    /// whose result is an order, the fingerprint of the order (`order_hash`).
    /// It must have been voted on under `kind`, so a heavy action cannot
    /// pass as an ordinary one. Only the executor may.
    pub fn consume(
        env: Env,
        id: u32,
        kind: Symbol,
        payload: BytesN<32>,
    ) -> Result<(), Error> {
        let r = rules(&env);
        r.executor.require_auth();
        let mut p = load(&env, id)?;
        if p.kind != kind {
            return Err(Error::WrongKind);
        }
        if p.used {
            return Err(Error::AlreadyUsed);
        }
        if !p.passed {
            return Err(Error::NotPassed);
        }
        let expected = if p.rule.threshold == Threshold::Order {
            order_hash(&env, &p.order)
        } else {
            p.options.get_unchecked(p.order.get_unchecked(0))
        };
        if expected != payload {
            return Err(Error::PayloadMismatch);
        }
        p.used = true;
        keep(&env, &Key::Proposal(id), &p);
        Executed { id }.publish(&env);
        Ok(())
    }

    /// Sets the rule of a kind of decision, for proposals opened from now
    /// on. Only the executor may, so only by a passed decision.
    pub fn set_rule(env: Env, kind: Symbol, rule: Rule) {
        let mut r = rules(&env);
        r.executor.require_auth();
        r.rules.set(kind, rule);
        env.storage().persistent().set(&Key::Rules, &r);
    }

    /// How many proposals have been opened; their numbers are 0 up to this.
    pub fn proposal_count(env: Env) -> u32 {
        env.storage().persistent().get(&Key::Next).unwrap_or(0)
    }

    pub fn status(env: Env, id: u32) -> Result<Status, Error> {
        Ok(status_of(&env, &load(&env, id)?))
    }

    pub fn proposal(env: Env, id: u32) -> Result<Proposal, Error> {
        load(&env, id)
    }

    /// A member's committed fingerprint, if they have committed.
    pub fn ballot_of(env: Env, id: u32, member: Address) -> Option<BytesN<32>> {
        let b: Option<Ballot> =
            env.storage().persistent().get(&Key::Ballot(id, member));
        b.map(|b| b.hash)
    }
}
