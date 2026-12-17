use crate::{
    ballot_hash, order_hash, Error, Rule, Status, Threshold, Votes, VotesClient,
};
use soroban_sdk::testutils::{Address as _, Ledger};
use soroban_sdk::{
    contract, contractimpl, map, symbol_short, vec, Address, BytesN, Env, Map,
    Symbol, Vec,
};

/// Stands in for a clan: members with a weight each, and nothing else.
#[contract]
struct Clan;

#[contractimpl]
impl Clan {
    pub fn add(env: Env, who: Address, weight: u32) {
        let mut all = Self::all(env.clone());
        all.set(who.clone(), weight);
        env.storage().persistent().set(&symbol_short!("all"), &all);
        let now = env.ledger().timestamp();
        env.storage()
            .persistent()
            .set(&(symbol_short!("at"), who), &now);
    }
    /// A weight goes up: the counter moves.
    pub fn raise(env: Env, who: Address, weight: u32) {
        Self::add(env.clone(), who, weight);
        let n = Self::epoch(env.clone());
        env.storage()
            .persistent()
            .set(&symbol_short!("epoch"), &(n + 1));
    }
    pub fn epoch(env: Env) -> u32 {
        env.storage()
            .persistent()
            .get(&symbol_short!("epoch"))
            .unwrap_or(0)
    }
    pub fn joined(env: Env, who: Address) -> u64 {
        env.storage()
            .persistent()
            .get(&(symbol_short!("at"), who))
            .unwrap_or(0)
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
        (symbol_short!("dissolve"), rule(Threshold::All, 100, 2)),
        (symbol_short!("order"), rule(Threshold::Order, 50, 2))
    ];
    let id =
        env.register(Votes, (&clan_id, &executor, WINDOW, REVEAL, 5u32, rules));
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

/// A proposal of one item, whose fingerprint is 10.
fn open(s: &Setup, kind: Symbol, subject: Option<Address>) -> u32 {
    s.votes.propose(
        &s.people.get_unchecked(0),
        &kind,
        &hash(&s.env, 1),
        &vec![&s.env, hash(&s.env, 10)],
        &subject,
        &s.env.ledger().timestamp(),
        &(s.env.ledger().timestamp() + WINDOW),
    )
}

/// A proposal of three items, fingerprints 20, 21 and 22.
fn open_three(s: &Setup, kind: Symbol) -> u32 {
    s.votes.propose(
        &s.people.get_unchecked(0),
        &kind,
        &hash(&s.env, 1),
        &vec![&s.env, hash(&s.env, 20), hash(&s.env, 21), hash(&s.env, 22)],
        &None,
        &s.env.ledger().timestamp(),
        &(s.env.ledger().timestamp() + WINDOW),
    )
}

fn salt(s: &Setup, who: u32) -> BytesN<32> {
    hash(&s.env, 100 + who as u8)
}

fn amounts(s: &Setup, a: &[i32]) -> Vec<i32> {
    let mut v = Vec::new(&s.env);
    for x in a {
        v.push_back(*x);
    }
    v
}

fn commit(s: &Setup, who: u32, id: u32, a: &[i32]) {
    let m = s.people.get_unchecked(who);
    let h = ballot_hash(&s.env, id, &m, &amounts(s, a), &salt(s, who));
    s.votes.commit(&m, &id, &h);
}

fn reveal(s: &Setup, who: u32, id: u32, a: &[i32]) {
    let m = s.people.get_unchecked(who);
    s.votes.reveal(&m, &id, &amounts(s, a), &salt(s, who));
}

fn at(s: &Setup, seconds: u64) {
    s.env.ledger().with_mut(|l| l.timestamp = seconds);
}

type Ballots<'a> = &'a [(u32, &'a [i32])];

/// Everyone commits; then the reveal period; everyone reveals; then closes.
fn run(s: &Setup, id: u32, ballots: Ballots) -> Status {
    for (who, a) in ballots {
        commit(s, *who, id, a);
    }
    at(s, WINDOW);
    for (who, a) in ballots {
        reveal(s, *who, id, a);
    }
    at(s, WINDOW + REVEAL);
    s.votes.finish(&id)
}

const YES: &[i32] = &[100];
const NO: &[i32] = &[-100];

#[test]
fn a_weighted_vote_is_decided_by_weight_not_by_heads() {
    // an operator weighs 3, four others weigh 1: 7 in all
    let s = setup(&[3, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // for: 300 + 100 + 100, against: 100, one abstains: 400 of 700
    let ballots: Ballots =
        &[(0, &[300]), (1, YES), (2, YES), (3, NO), (4, &[])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    assert_eq!(s.votes.proposal(&id).scores, vec![&s.env, 400i64]);
}

#[test]
fn a_vote_against_takes_weight_away() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // three for (300), two against (-200): 100 of 500 is not a majority
    let ballots: Ballots = &[(0, YES), (1, YES), (2, YES), (3, NO), (4, NO)];
    assert_eq!(run(&s, id, ballots), Status::Failed);
    assert_eq!(s.votes.proposal(&id).scores.get_unchecked(0), 100);
}

#[test]
fn the_threshold_is_counted_against_the_whole_weight() {
    let s = setup(&[1, 1, 1, 1, 1]);
    // three for, nobody else shows up: 300 of 500 is a majority
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(run(&s, id, &[(0, YES), (1, YES), (2, YES)]), Status::Passed);
    // the same three are not two thirds of the whole weight
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("remove"), None);
    assert_eq!(run(&s, id, &[(0, YES), (1, YES), (2, YES)]), Status::Failed);
}

#[test]
fn nobody_sees_a_ballot_before_the_reveal() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, YES);
    commit(&s, 2, id, NO);
    // the ledger holds only fingerprints, and no score yet
    assert!(s.votes.ballot_of(&id, &s.people.get_unchecked(1)).is_some());
    let p = s.votes.proposal(&id);
    assert_eq!(p.scores, vec![&s.env, 0i64]);
    assert_eq!(p.revealed, 0);
    // the same ballot by two members has two different fingerprints
    commit(&s, 3, id, YES);
    assert_ne!(
        s.votes.ballot_of(&id, &s.people.get_unchecked(1)),
        s.votes.ballot_of(&id, &s.people.get_unchecked(3))
    );
}

#[test]
fn a_member_can_change_their_ballot_until_the_window_ends() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, NO);
    commit(&s, 1, id, YES); // changed their mind
    commit(&s, 2, id, YES);
    commit(&s, 3, id, YES);
    at(&s, WINDOW);
    // only the last one reveals, and the first one no longer does
    let m = s.people.get_unchecked(1);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &amounts(&s, NO), &salt(&s, 1)),
        Err(Ok(Error::BadReveal))
    );
    reveal(&s, 1, id, YES);
    reveal(&s, 2, id, YES);
    reveal(&s, 3, id, YES);
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Passed);
}

#[test]
fn the_phases_are_kept() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    let m = s.people.get_unchecked(1);
    commit(&s, 1, id, YES);
    // too early to reveal or finish
    assert_eq!(
        s.votes.try_reveal(&m, &id, &amounts(&s, YES), &salt(&s, 1)),
        Err(Ok(Error::WrongPhase))
    );
    assert_eq!(s.votes.try_finish(&id), Err(Ok(Error::WrongPhase)));
    at(&s, WINDOW);
    assert_eq!(s.votes.status(&id), Status::Revealing);
    // too late to commit
    let late = s.people.get_unchecked(2);
    let h = ballot_hash(&s.env, id, &late, &amounts(&s, YES), &salt(&s, 2));
    assert_eq!(
        s.votes.try_commit(&late, &id, &h),
        Err(Ok(Error::WrongPhase))
    );
    reveal(&s, 1, id, YES);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &amounts(&s, YES), &salt(&s, 1)),
        Err(Ok(Error::AlreadyRevealed))
    );
    assert_eq!(s.votes.try_finish(&id), Err(Ok(Error::WrongPhase)));
    // too late to reveal
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.status(&id), Status::Closed);
    let other = s.people.get_unchecked(3);
    assert_eq!(
        s.votes
            .try_reveal(&other, &id, &amounts(&s, YES), &salt(&s, 3)),
        Err(Ok(Error::WrongPhase))
    );
}

#[test]
fn a_ballot_not_shown_counts_for_nothing() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    for w in 0..5 {
        commit(&s, w, id, YES);
    }
    at(&s, WINDOW);
    // only two show theirs: two of five is not a quorum of 50 percent
    reveal(&s, 0, id, YES);
    reveal(&s, 1, id, YES);
    at(&s, WINDOW + REVEAL);
    assert_eq!(s.votes.finish(&id), Status::Failed);
}

#[test]
fn a_ballot_may_not_spend_more_than_the_weight() {
    let s = setup(&[2, 1, 1, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let m = s.people.get_unchecked(1);
    // weight 1 may spend 100 in all, for and against together
    let over = [60, -60, 0];
    commit(&s, 1, id, &over);
    at(&s, WINDOW);
    assert_eq!(
        s.votes
            .try_reveal(&m, &id, &amounts(&s, &over), &salt(&s, 1)),
        Err(Ok(Error::OverBudget))
    );
    // a ballot with the wrong number of items is refused too
    let short = [50, 50];
    let m2 = s.people.get_unchecked(2);
    let h = ballot_hash(&s.env, id, &m2, &amounts(&s, &short), &salt(&s, 2));
    at(&s, 0);
    s.votes.commit(&m2, &id, &h);
    at(&s, WINDOW);
    assert_eq!(
        s.votes
            .try_reveal(&m2, &id, &amounts(&s, &short), &salt(&s, 2)),
        Err(Ok(Error::BadReveal))
    );
}

#[test]
fn a_wrong_amount_or_salt_is_refused() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, YES);
    at(&s, WINDOW);
    let m = s.people.get_unchecked(1);
    assert_eq!(
        s.votes.try_reveal(&m, &id, &amounts(&s, NO), &salt(&s, 1)),
        Err(Ok(Error::BadReveal))
    );
    assert_eq!(
        s.votes.try_reveal(&m, &id, &amounts(&s, YES), &salt(&s, 2)),
        Err(Ok(Error::BadReveal))
    );
    assert_eq!(
        s.votes.try_reveal(
            &s.people.get_unchecked(2),
            &id,
            &amounts(&s, YES),
            &salt(&s, 2)
        ),
        Err(Ok(Error::NoBallot))
    );
}

#[test]
fn abstaining_counts_for_the_quorum_and_for_no_item() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    // two for, three abstain: quorum is met, but 200 of 500 is no majority
    let ballots: Ballots = &[(0, YES), (1, YES), (2, &[]), (3, &[]), (4, &[])];
    assert_eq!(run(&s, id, ballots), Status::Failed);
    let p = s.votes.proposal(&id);
    assert_eq!(p.taking_part, 5);
    assert_eq!(p.scores, vec![&s.env, 200i64]);
}

#[test]
fn one_heavy_member_cannot_decide_alone() {
    // one member weighs 10, four weigh 1: the heavy one alone is a
    // majority of the weight, but the rule asks for 2 members
    let s = setup(&[10, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(run(&s, id, &[(0, &[1000])]), Status::Failed);
}

#[test]
fn the_one_it_is_about_cannot_vote_and_is_not_counted() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let subject = s.people.get_unchecked(4);
    let id = open(&s, symbol_short!("remove"), Some(subject.clone()));
    let p = s.votes.proposal(&id);
    assert_eq!((p.total, p.heads), (4, 4));
    let h = hash(&s.env, 9);
    assert_eq!(
        s.votes.try_commit(&subject, &id, &h),
        Err(Ok(Error::Conflict))
    );
    // three of the other four: 300 of 400 is over two thirds
    assert_eq!(run(&s, id, &[(0, YES), (1, YES), (2, YES)]), Status::Passed);
}

#[test]
fn someone_who_left_cannot_reveal() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 3, id, YES);
    s.clan.leave(&s.people.get_unchecked(3));
    at(&s, WINDOW);
    assert_eq!(
        s.votes.try_reveal(
            &s.people.get_unchecked(3),
            &id,
            &amounts(&s, YES),
            &salt(&s, 3)
        ),
        Err(Ok(Error::NotMember))
    );
}

#[test]
fn a_small_clan_needs_everyone() {
    // three members: every decision needs all of them
    let s = setup(&[1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(run(&s, id, &[(0, YES), (1, YES)]), Status::Failed);
    let s = setup(&[1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    assert_eq!(run(&s, id, &[(0, YES), (1, YES), (2, YES)]), Status::Passed);
}

#[test]
fn only_known_kinds_and_members_open_proposals() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let outsider = Address::generate(&s.env);
    let one = vec![&s.env, hash(&s.env, 10)];
    assert_eq!(
        s.votes.try_propose(
            &outsider,
            &symbol_short!("rule"),
            &hash(&s.env, 1),
            &one,
            &None,
            &s.env.ledger().timestamp(),
            &(s.env.ledger().timestamp() + WINDOW)
        ),
        Err(Ok(Error::NotMember))
    );
    assert_eq!(
        s.votes.try_propose(
            &s.people.get_unchecked(0),
            &symbol_short!("nope"),
            &hash(&s.env, 1),
            &one,
            &None,
            &s.env.ledger().timestamp(),
            &(s.env.ledger().timestamp() + WINDOW)
        ),
        Err(Ok(Error::UnknownKind))
    );
    let none: Vec<BytesN<32>> = Vec::new(&s.env);
    assert_eq!(
        s.votes.try_propose(
            &s.people.get_unchecked(0),
            &symbol_short!("rule"),
            &hash(&s.env, 1),
            &none,
            &None,
            &s.env.ledger().timestamp(),
            &(s.env.ledger().timestamp() + WINDOW)
        ),
        Err(Ok(Error::BadProposal))
    );
    assert_eq!(s.votes.try_status(&99), Err(Ok(Error::NotFound)));
}

#[test]
fn the_first_item_is_executed_once_by_the_executor_only() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    let rule = symbol_short!("rule");
    assert_eq!(
        s.votes.try_consume(&id, &rule, &hash(&s.env, 10)),
        Err(Ok(Error::NotPassed))
    );
    let ballots: Ballots = &[(0, YES), (1, YES), (2, YES)];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    assert_eq!(
        s.votes.try_consume(&id, &rule, &hash(&s.env, 11)),
        Err(Ok(Error::PayloadMismatch))
    );
    assert_eq!(
        s.votes
            .try_consume(&id, &symbol_short!("remove"), &hash(&s.env, 10)),
        Err(Ok(Error::WrongKind))
    );
    s.votes.consume(&id, &rule, &hash(&s.env, 10));
    assert_eq!(s.env.auths()[0].0, s.executor);
    assert_eq!(s.votes.status(&id), Status::Used);
    assert_eq!(
        s.votes.try_consume(&id, &rule, &hash(&s.env, 10)),
        Err(Ok(Error::AlreadyUsed))
    );
}

#[test]
fn someone_who_joined_after_the_opening_cannot_vote() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    s.env.ledger().set_timestamp(10);
    let late = Address::generate(&s.env);
    s.clan.add(&late, &1);
    let h = hash(&s.env, 50);
    assert_eq!(s.votes.try_commit(&late, &id, &h), Err(Ok(Error::Late)));
}

#[test]
fn a_weight_raised_after_the_opening_stops_new_ballots() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    s.clan.raise(&s.people.get_unchecked(1), &5);
    let h = hash(&s.env, 50);
    assert_eq!(
        s.votes.try_commit(&s.people.get_unchecked(0), &id, &h),
        Err(Ok(Error::Changed))
    );
}

#[test]
fn only_the_executor_changes_a_rule_and_only_for_new_proposals() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let old = open(&s, symbol_short!("rule"), None);
    let rule = Rule {
        threshold: Threshold::All,
        quorum_pct: 100,
        min_members: 5,
    };
    s.votes.set_rule(&symbol_short!("rule"), &rule);
    assert_eq!(s.env.auths()[0].0, s.executor);
    let new = open(&s, symbol_short!("rule"), None);
    assert_eq!(s.votes.proposal(&old).rule.threshold, Threshold::Majority);
    assert_eq!(s.votes.proposal(&new).rule.threshold, Threshold::All);
}

// Orders: three items, and the result is the items from first to last.

fn order_of(s: &Setup, id: u32) -> Vec<u32> {
    s.votes.proposal(&id).order
}

#[test]
fn an_order_follows_the_added_up_amounts() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    // item 2 is liked most, item 0 is disliked
    let ballots: Ballots =
        &[(0, &[-50, 0, 50]), (1, &[-50, 20, 30]), (2, &[-50, 0, 50])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    assert_eq!(order_of(&s, id), vec![&s.env, 2u32, 1, 0]);
    // a rejected item (below zero) stays, at the bottom
    assert!(s.votes.proposal(&id).scores.get_unchecked(0) < 0);
    assert_eq!(s.votes.proposal(&id).settled, vec![&s.env, 0u32, 0, 0]);
}

#[test]
fn a_heavier_member_wins_when_two_disagree_completely() {
    // weights 2 and 1, exactly opposite
    let s = setup(&[2, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let ballots: Ballots = &[(0, &[100, 0, -100]), (1, &[-50, 0, 50])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    assert_eq!(order_of(&s, id), vec![&s.env, 0u32, 1, 2]);
}

#[test]
fn equal_scores_go_to_the_heaviest_members_ballot() {
    // all three items end at zero, but the member of weight 2 put 0 first
    let s = setup(&[2, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let ballots: Ballots =
        &[(0, &[100, 0, -100]), (1, &[-50, 0, 50]), (2, &[-50, 0, 50])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    let p = s.votes.proposal(&id);
    assert_eq!(p.scores, vec![&s.env, 0i64, 0, 0]);
    assert_eq!(p.order, vec![&s.env, 0u32, 1, 2]);
    assert_eq!(p.settled, vec![&s.env, 0u32, 1, 1]);
}

#[test]
fn equal_weights_in_complete_disagreement_fall_to_the_proposers_list() {
    let s = setup(&[1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    // exactly opposite and of equal weight: nothing separates the items
    let ballots: Ballots = &[(0, &[50, 0, -50]), (1, &[-50, 0, 50])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    let p = s.votes.proposal(&id);
    assert_eq!(p.order, vec![&s.env, 0u32, 1, 2]);
    assert_eq!(p.settled, vec![&s.env, 0u32, 2, 2]);
}

#[test]
fn the_heaviest_members_ballot_counts_only_if_they_gave_one() {
    // the heavy member abstains, so the two lighter members break the tie
    let s = setup(&[3, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let ballots: Ballots = &[(0, &[]), (1, &[50, 0, -50]), (2, &[-50, 0, 50])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    let p = s.votes.proposal(&id);
    assert_eq!(p.top_weight, 1);
    assert_eq!(p.order, vec![&s.env, 0u32, 1, 2]);
    assert_eq!(p.settled, vec![&s.env, 0u32, 2, 2]);
}

#[test]
fn an_order_needs_a_quorum_and_a_minimum_but_no_threshold() {
    let s = setup(&[1, 1, 1, 1, 1]);
    // one member alone is below the minimum of 2
    let id = open_three(&s, symbol_short!("order"));
    assert_eq!(run(&s, id, &[(0, &[0, 0, 100])]), Status::Failed);
    // two of five is below a quorum of 50 percent, but with the small
    // clan rule off (five members) three is enough and no threshold applies
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let ballots: Ballots =
        &[(0, &[0, 0, 100]), (1, &[0, 0, 100]), (2, &[0, 0, 100])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
}

#[test]
fn an_order_is_executed_by_its_fingerprint() {
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open_three(&s, symbol_short!("order"));
    let kind = symbol_short!("order");
    let ballots: Ballots =
        &[(0, &[0, 50, 50]), (1, &[0, 0, 100]), (2, &[0, 0, 100])];
    assert_eq!(run(&s, id, ballots), Status::Passed);
    let order = order_of(&s, id);
    assert_eq!(order, vec![&s.env, 2u32, 1, 0]);
    // not the first item's fingerprint: the whole order's
    assert_eq!(
        s.votes.try_consume(&id, &kind, &hash(&s.env, 22)),
        Err(Ok(Error::PayloadMismatch))
    );
    let wrong = vec![&s.env, 0u32, 1, 2];
    assert_eq!(
        s.votes.try_consume(&id, &kind, &order_hash(&s.env, &wrong)),
        Err(Ok(Error::PayloadMismatch))
    );
    s.votes.consume(&id, &kind, &order_hash(&s.env, &order));
    assert_eq!(s.votes.status(&id), Status::Used);
}

#[test]
fn proposals_are_counted_and_announced() {
    use soroban_sdk::testutils::Events;
    let s = setup(&[1, 1, 1, 1, 1]);
    assert_eq!(s.votes.proposal_count(), 0);
    let id = open(&s, symbol_short!("rule"), None);
    // opening, counting and executing each announce themselves once
    assert_eq!(s.env.events().all().events().len(), 1);
    assert_eq!(s.votes.proposal_count(), 1);
    let ballots: Ballots = &[(0, YES), (1, YES), (2, YES)];
    run(&s, id, ballots);
    assert_eq!(s.env.events().all().events().len(), 1);
    s.votes
        .consume(&id, &symbol_short!("rule"), &hash(&s.env, 10));
    assert_eq!(s.env.events().all().events().len(), 1);
}

/// Fixed vectors, so every client (Go, page) can check it makes the same
/// fingerprints as the contract.
#[test]
fn fingerprints_match_the_published_vectors() {
    let env = Env::default();
    let who = Address::from_str(
        &env,
        "GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF",
    );
    let amounts = vec![&env, 100i32, -50, 0];
    let salt = BytesN::from_array(&env, &[9u8; 32]);
    let h = ballot_hash(&env, 7, &who, &amounts, &salt);
    assert_eq!(
        h.to_array(),
        hex32(
            "af86602c229dc2efb8ef2bf4028ca4300740c46dd964337924405d185fdd2f2a"
        )
    );
    let o = order_hash(&env, &vec![&env, 2u32, 0, 1]);
    assert_eq!(
        o.to_array(),
        hex32(
            "5dce2fe3acebbc3e1baac9dc14055323e291a7b926f693cf51670aa88531da03"
        )
    );
}

fn hex32(s: &str) -> [u8; 32] {
    let mut out = [0u8; 32];
    for i in 0..32 {
        out[i] = u8::from_str_radix(&s[i * 2..i * 2 + 2], 16).unwrap();
    }
    out
}

/// Proposes with the times given, as the first member.
fn open_at(s: &Setup, opens: u64, ends: u64) -> Result<u32, Error> {
    match s.votes.try_propose(
        &s.people.get_unchecked(0),
        &symbol_short!("rule"),
        &hash(&s.env, 1),
        &vec![&s.env, hash(&s.env, 10)],
        &None,
        &opens,
        &ends,
    ) {
        Ok(Ok(id)) => Ok(id),
        Err(Ok(e)) => Err(e),
        _ => panic!("unexpected"),
    }
}

#[test]
fn the_proposer_chooses_when_voting_opens_and_ends() {
    let s = setup(&[1, 1, 1, 1, 1]);
    s.env.ledger().set_timestamp(1_000_000);
    // opened in the past: voting runs at once and ends as chosen
    let past = open_at(&s, 500, 1_000_000 + WINDOW + 7).unwrap();
    let p = s.votes.proposal(&past);
    assert_eq!((p.opens, p.ends), (500, 1_000_000 + WINDOW + 7));
    assert_eq!(p.reveal_ends, p.ends + REVEAL);
    assert_eq!(s.votes.status(&past), Status::Voting);
    // opening later: nothing can be committed until then
    let later = open_at(&s, 1_050_000, 1_050_000 + WINDOW).unwrap();
    assert_eq!(s.votes.status(&later), Status::Scheduled);
    let who = s.people.get_unchecked(1);
    assert_eq!(
        s.votes.try_commit(&who, &later, &hash(&s.env, 50)),
        Err(Ok(Error::WrongPhase))
    );
    at(&s, 1_050_000);
    assert_eq!(s.votes.status(&later), Status::Voting);
    s.votes.commit(&who, &later, &hash(&s.env, 50));
}

#[test]
fn the_finish_cannot_be_too_soon_or_in_the_past() {
    let s = setup(&[1, 1, 1, 1, 1]);
    s.env.ledger().set_timestamp(1_000_000);
    let now = 1_000_000;
    // in the past, and shorter than the window from now
    assert_eq!(open_at(&s, now, now - 1), Err(Error::BadTime));
    assert_eq!(open_at(&s, now, now + WINDOW - 1), Err(Error::BadTime));
    assert!(open_at(&s, now, now + WINDOW).is_ok());
    // a late opening must also last the window from its own start
    assert_eq!(
        open_at(&s, now + 5000, now + 5000 + WINDOW - 1),
        Err(Error::BadTime)
    );
    // a backdated opening gives no shortcut: still a window from now
    assert_eq!(open_at(&s, 5, now + WINDOW - 1), Err(Error::BadTime));
}

#[test]
fn a_backdated_opening_does_not_lock_out_newer_members() {
    let s = setup(&[1, 1, 1, 1, 1]);
    s.env.ledger().set_timestamp(1_000);
    let newer = Address::generate(&s.env);
    s.clan.add(&newer, &1); // joins at 1_000, before the proposal is made
    s.env.ledger().set_timestamp(2_000);
    let id = open_at(&s, 10, 2_000 + WINDOW).unwrap();
    s.votes.commit(&newer, &id, &hash(&s.env, 50));
    // joining after the proposal was made is still too late
    s.env.ledger().set_timestamp(3_000);
    let after = Address::generate(&s.env);
    s.clan.add(&after, &1);
    assert_eq!(
        s.votes.try_commit(&after, &id, &hash(&s.env, 51)),
        Err(Ok(Error::Late))
    );
}

#[test]
fn committing_and_revealing_are_announced() {
    use soroban_sdk::testutils::Events;
    let s = setup(&[1, 1, 1, 1, 1]);
    let id = open(&s, symbol_short!("rule"), None);
    commit(&s, 1, id, YES);
    assert_eq!(s.env.events().all().events().len(), 1);
    // a replaced ballot is announced again
    commit(&s, 1, id, NO);
    assert_eq!(s.env.events().all().events().len(), 1);
    at(&s, WINDOW);
    reveal(&s, 1, id, NO);
    assert_eq!(s.env.events().all().events().len(), 1);
}

/// Writes the events of one full vote as the RPC would give them, so the Go
/// decoder is tested on what the contract really emits. Run
/// `WRITE_FIXTURES=1 cargo test events_fixture` to write the file.
#[test]
fn events_fixture() {
    use soroban_sdk::testutils::Events;
    use soroban_sdk::xdr::{ContractEventBody, Limits, WriteXdr};
    let s = setup(&[1, 1, 1, 1, 1]);
    let mut out = std::vec::Vec::new();
    let mut take = |name: &str| {
        for e in s.env.events().all().events() {
            let ContractEventBody::V0(v) = &e.body;
            let topics: std::vec::Vec<std::string::String> = v
                .topics
                .iter()
                .map(|t| t.to_xdr_base64(Limits::none()).unwrap())
                .collect();
            out.push(std::format!(
                "{{\"after\":\"{}\",\"topics\":[\"{}\"],\"value\":\"{}\"}}",
                name,
                topics.join("\",\""),
                v.data.to_xdr_base64(Limits::none()).unwrap()
            ));
        }
    };
    s.env.ledger().set_timestamp(1_000);
    let id = open(&s, symbol_short!("rule"), None);
    take("propose");
    commit(&s, 1, id, &[50]);
    take("commit");
    at(&s, 1_000 + WINDOW);
    reveal(&s, 1, id, &[50]);
    take("reveal");
    at(&s, 1_000 + WINDOW + REVEAL);
    s.votes.finish(&id);
    take("finish");
    if std::env::var("WRITE_FIXTURES").is_ok() {
        std::fs::create_dir_all("testdata").unwrap();
        let body = std::format!("[\n{}\n]\n", out.join(",\n"));
        std::fs::write("testdata/events.json", body).unwrap();
    }
    assert_eq!(out.len(), 4);
}
