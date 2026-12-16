use crate::{ballot_hash, Error, Rule, Status, Threshold, Votes, VotesClient, ABSTAIN};
use soroban_sdk::testutils::{Address as _, Ledger};
use soroban_sdk::{
    contract, contractimpl, map, symbol_short, vec, Address, BytesN, Env, Map, Symbol, Vec,
};

/// Stands in for a clan: members with a weight each, and nothing else.
#[contract]
struct Clan;

#[contractimpl]
impl Clan {
    pub fn add(env: Env, who: Address, weight: u32) {
        let mut all = Self::all(env.clone());
        all.set(who, weight);
        env.storage().persistent().set(&symbol_short!("all"), &all);
    }
    pub fn leave(env: Env, who: Address) {
        let mut all = Self::all(env.clone());
        all.remove(who);
        env.storage().persistent().set(&symbol_short!("all"), &all);
    }
    pub fn all(env: Env) -> Map<Address, u32> {
        env.storage()
            .persistent()
            .get(&symbol_short!("all"))
            .unwrap_or(Map::new(&env))
    }
    pub fn is_member(env: Env, who: Address) -> bool {
        Self::all(env).contains_key(who)
    }
    pub fn member_count(env: Env) -> u32 {
        Self::all(env).len()
    }
    pub fn weight(env: Env, who: Address) -> u32 {
        Self::all(env).get(who).unwrap_or(0)
    }
    pub fn total_weight(env: Env) -> u32 {
        Self::all(env).values().iter().sum()
    }
}

const WINDOW: u64 = 3 * 24 * 3600;
const REVEAL: u64 = 24 * 3600;

struct Setup<'a> {
    env: Env,
    votes: VotesClient<'a>,
    clan: ClanClient<'a>,
    people: Vec<Address>,
    executor: Address,
}

/// One member for each weight given.
fn setup<'a>(weights: &[u32]) -> Setup<'a> {
    let env = Env::default();
    env.mock_all_auths();
    let clan_id = env.register(Clan, ());
    let clan = ClanClient::new(&env, &clan_id);
    let mut people = Vec::new(&env);
    for w in weights {
        let who = Address::generate(&env);
        clan.add(&who, w);
        people.push_back(who);
    }
    let executor = Address::generate(&env);
    let rule = |threshold, quorum_pct, min_members| Rule {
        threshold,
        quorum_pct,
        min_members,
    };
    let rules = map![
        &env,
        (symbol_short!("rule"), rule(Threshold::Majority, 50, 2)),
        (symbol_short!("remove"), rule(Threshold::TwoThirds, 60, 3)),
        (symbol_short!("dissolve"), rule(Threshold::All, 100, 2))
    ];
    let id = env.register(Votes, (&clan_id, &executor, WINDOW, REVEAL, 5u32, rules));
    let votes = VotesClient::new(&env, &id);
    Setup {
        env,
        votes,
        clan,
        people,
        executor,
    }
}

fn hash(env: &Env, b: u8) -> BytesN<32> {
    BytesN::from_array(env, &[b; 32])
}

/// A proposal of two options, 10 and 11 being what they would execute.
fn open(s: &Setup, kind: Symbol, subject: Option<Address>) -> u32 {
    s.votes.propose(
        &s.people.get_unchecked(0),
        &kind,
        &hash(&s.env, 1),
        &vec![&s.env, hash(&s.env, 10), hash(&s.env, 11)],
        &subject,
    )
}

fn salt(s: &Setup, who: u32) -> BytesN<32> {
    hash(&s.env, 100 + who as u8)
}

fn commit(s: &Setup, who: u32, id: u32, option: u32) {
    let m = s.people.get_unchecked(who);
    let h = ballot_hash(&s.env, id, &m, option, &salt(s, who));
    s.votes.commit(&m, &id, &h);
}

fn reveal(s: &Setup, who: u32, id: u32, option: u32) {
    let m = s.people.get_unchecked(who);
    s.votes.reveal(&m, &id, &option, &salt(s, who));
}

fn at(s: &Setup, seconds: u64) {
    s.env.ledger().with_mut(|l| l.timestamp = seconds);
}

/// Everyone commits; then the reveal period; everyone reveals; then closes.
fn run(s: &Setup, id: u32, choices: &[(u32, u32)]) -> Status {
    for (who, option) in choices {
        commit(s, *who, id, *option);
    }
    at(s, WINDOW);
    for (who, option) in choices {
        reveal(s, *who, id, *option);
    }
    at(s, WINDOW + REVEAL);
    s.votes.finish(&id)
}

#[test]
fn a_weighted_vote_is_decided_by_weight_not_by_heads() {
    // an operator weighs 3, four others weigh 1: 7 in all
    let s = setup(&[3, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // the operator and one more say option 0 (4 of 7), three say option 1 (3)
    let status = run(&s, id, &[(0, 0), (1, 0), (2, 1), (3, 1), (4, 1)]);
    assert_eq!(status, Status::Passed);
    assert_eq!(s.votes.proposal(&id).winner, Some(0));
}

#[test]
fn nobody_sees_a_choice_before_the_reveal() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, 0);
    commit(&s, 2, id, 1);
    // the ledger holds only fingerprints, and no tally yet
    assert!(s.votes.ballot_of(&id, &s.people.get_unchecked(1)).is_some());
    let p = s.votes.proposal(&id);
    assert_eq!(p.tally, vec![&s.env, 0u32, 0u32]);
    assert_eq!(p.revealed, 0);
    // the same choice by two members has two different fingerprints
    commit(&s, 3, id, 0);
    assert_ne!(
        s.votes.ballot_of(&id, &s.people.get_unchecked(1)),
        s.votes.ballot_of(&id, &s.people.get_unchecked(3))
    );
}

#[test]
fn a_member_can_change_their_ballot_until_the_window_ends() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, 0);
    commit(&s, 1, id, 1); // changed their mind
    commit(&s, 2, id, 1);
    commit(&s, 3, id, 1);
    at(&s, WINDOW);
    // only the last one reveals, and the first one no longer does
    let m = s.people.get_unchecked(1);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &0, &salt(&s, 1)),
        Err(Ok(Error::BadReveal))
    );
    reveal(&s, 1, id, 1);
    reveal(&s, 2, id, 1);
    reveal(&s, 3, id, 1);
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Passed);
    assert_eq!(s.votes.proposal(&id).winner, Some(1));
}

#[test]
fn the_phases_are_kept() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    let m = s.people.get_unchecked(1);
    commit(&s, 1, id, 0);
    // too early to reveal or finish
    assert_eq!(
        s.votes.try_reveal(&m, &id, &0, &salt(&s, 1)),
        Err(Ok(Error::WrongPhase))
    );
    assert_eq!(s.votes.try_finish(&id), Err(Ok(Error::WrongPhase)));
    at(&s, WINDOW);
    assert_eq!(s.votes.status(&id), Status::Revealing);
    // too late to commit
    let h = ballot_hash(&s.env, id, &s.people.get_unchecked(2), 0, &salt(&s, 2));
    assert_eq!(
        s.votes.try_commit(&s.people.get_unchecked(2), &id, &h),
        Err(Ok(Error::WrongPhase))
    );
    reveal(&s, 1, id, 0);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &0, &salt(&s, 1)),
        Err(Ok(Error::AlreadyRevealed))
    );
    assert_eq!(s.votes.try_finish(&id), Err(Ok(Error::WrongPhase)));
    // too late to reveal
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.status(&id), Status::Closed);
    assert_eq!(
        s.votes
            .try_reveal(&s.people.get_unchecked(3), &id, &0, &salt(&s, 3)),
        Err(Ok(Error::WrongPhase))
    );
}

#[test]
fn a_ballot_not_shown_counts_for_nothing() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    for w in 0..5 {
        commit(&s, w, id, 0);
    }
    at(&s, WINDOW);
    // only two show theirs: two of five is not a quorum of 50 percent
    reveal(&s, 0, id, 0);
    reveal(&s, 1, id, 0);
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Failed);
}

#[test]
fn a_wrong_option_or_salt_is_refused() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, 0);
    at(&s, WINDOW);
    let m = s.people.get_unchecked(1);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &1, &salt(&s, 1)),
        Err(Ok(Error::BadReveal))
    );
    assert_eq!(
        s.votes.try_reveal(&m, &id, &0, &hash(&s.env, 1)),
        Err(Ok(Error::BadReveal))
    );
    // and one who never committed has nothing to show
    assert_eq!(
        s.votes
            .try_reveal(&s.people.get_unchecked(2), &id, &0, &salt(&s, 2)),
        Err(Ok(Error::NoBallot))
    );
}

#[test]
fn abstaining_counts_for_the_quorum_and_for_no_option() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // three abstain, two choose option 0: the quorum is met, but 2 of 5 is
    // not more than half
    let status = run(
        &s,
        id,
        &[(0, ABSTAIN), (1, ABSTAIN), (2, ABSTAIN), (3, 0), (4, 0)],
    );
    assert_eq!(status, Status::Failed);
    let p = s.votes.proposal(&id);
    assert_eq!(p.abstained, 3);
    assert_eq!(p.tally, vec![&s.env, 2u32, 0u32]);
}

#[test]
fn the_threshold_is_counted_against_the_whole_weight() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // three of five vote and all three agree: 3 of 5 is more than half
    assert_eq!(run(&s, id, &[(0, 0), (1, 0), (2, 0)]), Status::Passed);
    // but two of five agreeing, with no one else, is not
    let id = open(&s, symbol_short!("rule"), None);
    at(&s, WINDOW + REVEAL);
    let t = WINDOW + REVEAL;
    for (who, option) in [(0u32, 0u32), (1, 0)] {
        commit(&s, who, id, option);
    }
    at(&s, t + WINDOW);
    reveal(&s, 0, id, 0);
    reveal(&s, 1, id, 0);
    at(&s, t + WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Failed);
}

#[test]
fn one_heavy_member_cannot_decide_alone() {
    // one weighs 10, four weigh 1
    let s = setup(&[10, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("remove"), None);
    // the heavy one alone has more than the weight needed, but "remove" asks
    // for at least three different members to take part
    assert_eq!(run(&s, id, &[(0, 0), (1, 0)]), Status::Failed);
}

#[test]
fn a_tie_does_not_pass() {
    let s = setup(&[1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // four members is a small clan, so everyone is needed anyway; use more
    let _ = id;
    let s = setup(&[1, 1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    let status = run(&s, id, &[(0, 0), (1, 0), (2, 0), (3, 1), (4, 1), (5, 1)]);
    assert_eq!(status, Status::Failed);
}

#[test]
fn a_small_clan_needs_everyone() {
    let s = setup(&[1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(s.votes.proposal(&id).rule.threshold, Threshold::All);
    assert_eq!(run(&s, id, &[(0, 0), (1, 0)]), Status::Failed);
    let id = open(&s, symbol_short!("rule"), None);
    let t = WINDOW + REVEAL;
    for w in 0..3 {
        commit(&s, w, id, 0);
    }
    at(&s, t + WINDOW);
    for w in 0..3 {
        reveal(&s, w, id, 0);
    }
    at(&s, t + WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Passed);
}

#[test]
fn the_one_it_is_about_cannot_vote_and_is_not_counted() {
    let s = setup(&[1, 1, 1, 1, 1, 1]);
    let subject = s.people.get_unchecked(5);
    let id = open(&s, symbol_short!("remove"), Some(subject.clone()));
    let p = s.votes.proposal(&id);
    assert_eq!((p.total, p.heads), (5, 5));
    let h = ballot_hash(&s.env, id, &subject, 0, &salt(&s, 5));
    assert_eq!(
        s.votes.try_commit(&subject, &id, &h),
        Err(Ok(Error::Conflict))
    );
    // two thirds of the five others is four of five
    assert_eq!(
        run(&s, id, &[(0, 0), (1, 0), (2, 0), (3, 0)]),
        Status::Passed
    );
}

#[test]
fn someone_who_left_cannot_reveal() {
    let s = setup(&[1, 1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    for w in 0..4 {
        commit(&s, w, id, 0);
    }
    commit(&s, 5, id, 0);
    at(&s, WINDOW);
    s.clan.leave(&s.people.get_unchecked(5));
    let leaver = s.people.get_unchecked(5);
    assert_eq!(
        s.votes.try_reveal(&leaver, &id, &0, &salt(&s, 5)),
        Err(Ok(Error::NotMember))
    );
    for w in 0..4 {
        reveal(&s, w, id, 0);
    }
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Passed);
    assert_eq!(s.votes.proposal(&id).revealed, 4);
}

#[test]
fn only_members_propose_and_commit_and_the_kind_must_be_known() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let stranger = Address::generate(&s.env);
    let two = vec![&s.env, hash(&s.env, 10), hash(&s.env, 11)];
    let ask = |who: &Address, kind: Symbol, options: Vec<BytesN<32>>| {
        s.votes
            .try_propose(who, &kind, &hash(&s.env, 1), &options, &None)
    };
    assert_eq!(
        ask(&stranger, symbol_short!("rule"), two.clone()),
        Err(Ok(Error::NotMember))
    );
    assert_eq!(
        ask(
            &s.people.get_unchecked(0),
            symbol_short!("nope"),
            two.clone()
        ),
        Err(Ok(Error::UnknownKind))
    );
    // one option is not a choice
    assert_eq!(
        ask(
            &s.people.get_unchecked(0),
            symbol_short!("rule"),
            vec![&s.env, hash(&s.env, 10)]
        ),
        Err(Ok(Error::BadProposal))
    );
    let id = open(&s, symbol_short!("rule"), None);
    let h = ballot_hash(&s.env, id, &stranger, 0, &hash(&s.env, 7));
    assert_eq!(
        s.votes.try_commit(&stranger, &id, &h),
        Err(Ok(Error::NotMember))
    );
    assert_eq!(s.votes.try_status(&99), Err(Ok(Error::NotFound)));
}

#[test]
fn the_winning_option_is_executed_once_by_the_executor_only() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(
        s.votes.try_consume(&id, &hash(&s.env, 11)),
        Err(Ok(Error::NotPassed))
    );
    assert_eq!(run(&s, id, &[(0, 1), (1, 1), (2, 1)]), Status::Passed);
    // option 1 won, so only option 1's fingerprint can be executed
    assert_eq!(
        s.votes.try_consume(&id, &hash(&s.env, 10)),
        Err(Ok(Error::PayloadMismatch))
    );
    s.votes.consume(&id, &hash(&s.env, 11));
    assert_eq!(s.env.auths()[0].0, s.executor);
    assert_eq!(s.votes.status(&id), Status::Used);
    assert_eq!(
        s.votes.try_consume(&id, &hash(&s.env, 11)),
        Err(Ok(Error::AlreadyUsed))
    );
}
