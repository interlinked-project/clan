use crate::{action_hash, Action, Clan, ClanClient, Error, Rule, Threshold};
use crate::{ROLE_AGENT, ROLE_OPERATOR, ROLE_PARTNER};
use soroban_sdk::testutils::{Address as _, AuthorizedFunction, Ledger};
use soroban_sdk::xdr::ToXdr;
use soroban_sdk::{map, symbol_short, vec, Address, BytesN, Env, IntoVal, Vec};

mod votes {
    soroban_sdk::contractimport!(
        file = "target/wasm32v1-none/release/votes.wasm"
    );
}

const WINDOW: u64 = 3 * 24 * 3600;
const REVEAL: u64 = 24 * 3600;

struct Setup<'a> {
    env: Env,
    clan: ClanClient<'a>,
    votes: votes::Client<'a>,
    founders: Vec<Address>,
}

fn bytes(env: &Env, b: u8) -> BytesN<32> {
    BytesN::from_array(env, &[b; 32])
}

fn setup<'a>(founders: u32) -> Setup<'a> {
    let env = Env::default();
    env.mock_all_auths();
    let mut list = Vec::new(&env);
    for _ in 0..founders {
        list.push_back(Address::generate(&env));
    }
    let id = env.register(Clan, (&list, bytes(&env, 7)));
    let clan = ClanClient::new(&env, &id);
    let rule = |threshold, quorum_pct, min_members| votes::Rule {
        threshold,
        quorum_pct,
        min_members,
    };
    let rules = map![
        &env,
        (
            symbol_short!("rule"),
            rule(votes::Threshold::Majority, 50, 2)
        ),
        (
            symbol_short!("heavy"),
            rule(votes::Threshold::TwoThirds, 60, 3)
        )
    ];
    let v = env.register(votes::WASM, (&id, &id, WINDOW, REVEAL, 5u32, rules));
    let votes = votes::Client::new(&env, &v);
    clan.bind_votes(&v);
    // everyone joined in the second before any proposal opens
    env.ledger().set_timestamp(1);
    Setup {
        env,
        clan,
        votes,
        founders: list,
    }
}

/// Invites and accepts, so the account is a member.
fn admit(s: &Setup, sponsor: &Address) -> Address {
    let who = Address::generate(&s.env);
    s.clan.invite(sponsor, &who);
    s.clan.accept(&who, &1);
    who
}

fn salt(env: &Env, n: u8) -> BytesN<32> {
    bytes(env, 100 + n)
}

/// Everyone in `people` votes for (0) or against the action and the decision is
/// counted. Returns the proposal number.
fn decide(
    s: &Setup,
    kind: &str,
    action: &Action,
    people: &[Address],
    option: u32,
) -> u32 {
    let env = &s.env;
    let subject = match action {
        Action::Remove(w) => Some(w.clone()),
        _ => None,
    };
    let kind = soroban_sdk::Symbol::new(env, kind);
    let options = vec![env, action_hash(env, action)];
    // 0 = for the action, anything else = against it; each gives the whole
    // of their own weight
    let sign: i32 = if option == 0 { 1 } else { -1 };
    let amounts_of =
        |who: &Address| vec![env, sign * 100 * s.clan.weight(who) as i32];
    let id = s.votes.propose(
        &people[0],
        &kind,
        &bytes(env, 1),
        &options,
        &subject,
        &env.ledger().timestamp(),
        &(env.ledger().timestamp() + WINDOW),
    );
    let hash = |who: &Address, n: u8| {
        let b = (id, who.clone(), amounts_of(who), salt(env, n)).to_xdr(env);
        env.crypto().sha256(&b).to_bytes()
    };
    for (n, who) in people.iter().enumerate() {
        s.votes.commit(who, &id, &hash(who, n as u8));
    }
    let now = env.ledger().timestamp();
    env.ledger().set_timestamp(now + WINDOW);
    for (n, who) in people.iter().enumerate() {
        s.votes
            .reveal(who, &id, &amounts_of(who), &salt(env, n as u8));
    }
    env.ledger().set_timestamp(now + WINDOW + REVEAL);
    s.votes.finish(&id);
    id
}

fn all(s: &Setup) -> [Address; 3] {
    [
        s.founders.get_unchecked(0),
        s.founders.get_unchecked(1),
        s.founders.get_unchecked(2),
    ]
}

#[test]
fn founders_are_members_and_nobody_else() {
    let s = setup(3);
    assert_eq!(s.clan.member_count(), 3);
    assert_eq!(s.clan.total_weight(), 3);
    for f in s.founders.iter() {
        assert!(s.clan.is_member(&f));
        assert_eq!(s.clan.weight(&f), 1);
    }
    assert!(!s.clan.is_member(&Address::generate(&s.env)));
    assert_eq!(s.clan.charter(), (1, bytes(&s.env, 7)));
}

#[test]
fn only_a_member_can_prove_an_account() {
    let s = setup(3);
    let what = bytes(&s.env, 9);
    s.clan.prove(&s.founders.get(0).unwrap(), &what);
    let stranger = Address::generate(&s.env);
    assert_eq!(
        s.clan.try_prove(&stranger, &what),
        Err(Ok(Error::NotMember))
    );
    // it asks for the account's own approval, of exactly this fingerprint,
    // and changes nothing
    let before = s.clan.member_count();
    let who = s.founders.get(1).unwrap();
    s.clan.prove(&who, &what);
    let auths = s.env.auths();
    let (signer, invocation) = &auths[0];
    assert_eq!(signer, &who);
    match &invocation.function {
        AuthorizedFunction::Contract((_, name, args)) => {
            assert_eq!(*name, symbol_short!("prove"));
            assert_eq!(args.len(), 2);
            let got: BytesN<32> = args.get(1).unwrap().into_val(&s.env);
            assert_eq!(got, what);
        }
        _ => panic!("not a contract call"),
    }
    assert_eq!(s.clan.member_count(), before);
}

#[test]
#[should_panic]
fn fewer_than_three_cannot_found() {
    let env = Env::default();
    env.mock_all_auths();
    let two = vec![&env, Address::generate(&env), Address::generate(&env)];
    env.register(Clan, (&two, bytes(&env, 7)));
}

#[test]
#[should_panic]
fn a_repeated_founder_cannot_found() {
    let env = Env::default();
    env.mock_all_auths();
    let a = Address::generate(&env);
    let twice = vec![&env, a.clone(), Address::generate(&env), a];
    env.register(Clan, (&twice, bytes(&env, 7)));
}

#[test]
fn the_voting_contract_is_named_once() {
    let s = setup(3);
    let other = Address::generate(&s.env);
    assert_eq!(s.clan.try_bind_votes(&other), Err(Ok(Error::Binding)));
    assert_eq!(s.clan.votes(), Some(s.votes.address.clone()));
}

#[test]
fn join_by_sponsor_and_acceptance() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let who = Address::generate(&s.env);
    s.clan.invite(&f, &who);
    assert!(!s.clan.is_member(&who));
    s.clan.accept(&who, &1);
    assert!(s.clan.is_member(&who));
    assert_eq!(s.clan.member_count(), 4);
    assert_eq!(s.clan.member(&who).unwrap().sponsor, f);
}

#[test]
fn two_open_invitations_at_most() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let (a, b, c) = (
        Address::generate(&s.env),
        Address::generate(&s.env),
        Address::generate(&s.env),
    );
    s.clan.invite(&f, &a);
    s.clan.invite(&f, &b);
    assert_eq!(s.clan.try_invite(&f, &c), Err(Ok(Error::TooManyInvites)));
    s.clan.accept(&a, &1);
    s.clan.invite(&f, &c);
    s.clan.withdraw(&f, &b);
    assert_eq!(s.clan.try_accept(&b, &1), Err(Ok(Error::NoInvite)));
}

#[test]
fn strangers_and_members_cannot_be_invited_wrongly() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let stranger = Address::generate(&s.env);
    let other = Address::generate(&s.env);
    assert_eq!(
        s.clan.try_invite(&stranger, &other),
        Err(Ok(Error::NotMember))
    );
    let g = s.founders.get_unchecked(1);
    assert_eq!(s.clan.try_invite(&f, &g), Err(Ok(Error::AlreadyMember)));
    s.clan.invite(&f, &other);
    assert_eq!(s.clan.try_invite(&g, &other), Err(Ok(Error::InviteOpen)));
    assert_eq!(s.clan.try_accept(&stranger, &1), Err(Ok(Error::NoInvite)));
}

#[test]
fn leaving_is_at_once_and_a_gone_sponsor_blocks_acceptance() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let a = admit(&s, &f);
    let who = Address::generate(&s.env);
    s.clan.invite(&a, &who);
    s.clan.leave(&a);
    assert!(!s.clan.is_member(&a));
    assert_eq!(s.clan.member_count(), 3);
    assert_eq!(s.clan.try_accept(&who, &1), Err(Ok(Error::SponsorGone)));
    assert_eq!(s.clan.try_leave(&a), Err(Ok(Error::NotMember)));
}

#[test]
fn roles_are_declared_and_the_operator_role_is_not() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    s.clan.declare(&f, &ROLE_PARTNER);
    s.clan.declare(&f, &ROLE_AGENT);
    assert_eq!(s.clan.member(&f).unwrap().roles, 3);
    assert_eq!(s.clan.holders(&ROLE_PARTNER), 1);
    assert_eq!(
        s.clan.try_declare(&f, &ROLE_OPERATOR),
        Err(Ok(Error::BadRole))
    );
    s.clan.drop_role(&f, &ROLE_PARTNER);
    assert_eq!(s.clan.holders(&ROLE_PARTNER), 0);
    assert_eq!(s.clan.member(&f).unwrap().roles, 2);
}

#[test]
fn a_decision_grants_the_operator_role_once() {
    let s = setup(3);
    let people = all(&s);
    let target = people[1].clone();
    let act = Action::GrantRole(ROLE_OPERATOR, target.clone());
    let id = decide(&s, "rule", &act, &people, 0);
    s.clan.apply(&id, &act);
    assert_eq!(s.clan.member(&target).unwrap().roles, ROLE_OPERATOR);
    assert_eq!(s.clan.holders(&ROLE_OPERATOR), 1);
    assert!(s.clan.try_apply(&id, &act).is_err());
}

#[test]
fn only_what_was_voted_on_can_be_applied() {
    let s = setup(3);
    let people = all(&s);
    let voted = Action::GrantRole(ROLE_OPERATOR, people[1].clone());
    let id = decide(&s, "rule", &voted, &people, 0);
    let other = Action::GrantRole(ROLE_OPERATOR, people[2].clone());
    assert!(s.clan.try_apply(&id, &other).is_err());
    assert_eq!(s.clan.holders(&ROLE_OPERATOR), 0);
}

#[test]
fn a_vote_against_does_nothing() {
    let s = setup(3);
    let people = all(&s);
    let act = Action::GrantRole(ROLE_OPERATOR, people[1].clone());
    let id = decide(&s, "rule", &act, &people, 1);
    assert!(s.clan.try_apply(&id, &act).is_err());
    assert_eq!(s.clan.holders(&ROLE_OPERATOR), 0);
}

#[test]
fn a_decision_removes_a_member_who_cannot_vote_on_it() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let extra = admit(&s, &f);
    let people = all(&s);
    let act = Action::Remove(extra.clone());
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    assert!(!s.clan.is_member(&extra));
    assert_eq!(s.clan.member_count(), 3);
}

#[test]
fn only_operators_carry_extra_weight() {
    let s = setup(3);
    let people = all(&s);
    // partner and agent are declared by the member, so they weigh nothing
    s.clan.declare(&people[0], &ROLE_PARTNER);
    s.clan.declare(&people[0], &ROLE_AGENT);
    let act = Action::SetRoleWeight(ROLE_OPERATOR, 3);
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    assert_eq!(s.clan.weight(&people[0]), 1);
    assert_eq!(s.clan.total_weight(), 3);
    let grant = Action::GrantRole(ROLE_OPERATOR, people[1].clone());
    let id = decide(&s, "rule", &grant, &people, 0);
    s.clan.apply(&id, &grant);
    assert_eq!(s.clan.weight(&people[1]), 3);
    assert_eq!(s.clan.total_weight(), 5);
    s.clan.drop_role(&people[1], &ROLE_OPERATOR);
    assert_eq!(s.clan.total_weight(), 3);
}

#[test]
fn an_action_must_be_voted_on_under_its_own_kind() {
    let s = setup(3);
    let people = all(&s);
    // a weight change and a removal passed as ordinary decisions
    for act in [
        Action::SetRoleWeight(ROLE_OPERATOR, 6),
        Action::Remove(people[2].clone()),
        Action::Charter(bytes(&s.env, 9)),
        Action::RevokeRole(ROLE_OPERATOR, people[1].clone()),
    ] {
        let id = decide(&s, "rule", &act, &people[..2], 0);
        assert!(s.clan.try_apply(&id, &act).is_err());
    }
    assert_eq!(s.clan.total_weight(), 3);
    assert_eq!(s.clan.member_count(), 3);
    assert_eq!(s.clan.charter().0, 1);
}

#[test]
fn the_entry_is_named_only_by_a_heavy_decision() {
    let s = setup(3);
    let people = all(&s);
    let cms = Address::generate(&s.env);
    assert_eq!(s.clan.entry(), None);
    let act = Action::SetEntry(cms.clone());
    // an ordinary decision cannot name it
    let id = decide(&s, "rule", &act, &people[..2], 0);
    assert!(s.clan.try_apply(&id, &act).is_err());
    assert_eq!(s.clan.entry(), None);
    // a heavy one can, once
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    assert_eq!(s.clan.entry(), Some(cms));
    assert!(s.clan.try_apply(&id, &act).is_err());
}

#[test]
fn raising_a_weight_stops_ballots_on_older_proposals() {
    let s = setup(3);
    let people = all(&s);
    let act = Action::SetRoleWeight(ROLE_OPERATOR, 5);
    let id = decide(&s, "heavy", &act, &people, 0);
    let before = s.clan.epoch();
    // a proposal opened before the raise
    let open_id = s.votes.propose(
        &people[0],
        &soroban_sdk::Symbol::new(&s.env, "heavy"),
        &bytes(&s.env, 1),
        &vec![&s.env, bytes(&s.env, 2), bytes(&s.env, 3)],
        &None,
        &s.env.ledger().timestamp(),
        &(s.env.ledger().timestamp() + WINDOW),
    );
    s.clan.apply(&id, &act);
    assert_eq!(s.clan.epoch(), before + 1);
    let h = bytes(&s.env, 50);
    assert!(s.votes.try_commit(&people[0], &open_id, &h).is_err());
}

#[test]
fn a_decision_changes_the_rule_for_new_proposals() {
    let s = setup(3);
    let people = all(&s);
    let rule = Rule {
        threshold: Threshold::All,
        quorum_pct: 100,
        min_members: 3,
    };
    let kind = soroban_sdk::Symbol::new(&s.env, "rule");
    let act = Action::SetRule(kind.clone(), rule);
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    let new = s.votes.propose(
        &people[0],
        &kind,
        &bytes(&s.env, 1),
        &vec![&s.env, bytes(&s.env, 2), bytes(&s.env, 3)],
        &None,
        &s.env.ledger().timestamp(),
        &(s.env.ledger().timestamp() + WINDOW),
    );
    assert_eq!(s.votes.proposal(&new).rule.threshold, votes::Threshold::All);
}

#[test]
fn a_new_charter_needs_a_new_signature() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let people = all(&s);
    let waiting = Address::generate(&s.env);
    s.clan.invite(&f, &waiting);
    let act = Action::Charter(bytes(&s.env, 9));
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    assert_eq!(s.clan.charter(), (2, bytes(&s.env, 9)));
    assert_eq!(
        s.clan.try_accept(&waiting, &1),
        Err(Ok(Error::WrongCharter))
    );
    s.clan.accept(&waiting, &2);
    assert_eq!(s.clan.member(&waiting).unwrap().charter, 2);
}

#[test]
fn nothing_applies_before_votes_is_named() {
    let env = Env::default();
    env.mock_all_auths();
    let list = vec![
        &env,
        Address::generate(&env),
        Address::generate(&env),
        Address::generate(&env),
    ];
    let id = env.register(Clan, (&list, bytes(&env, 7)));
    let clan = ClanClient::new(&env, &id);
    assert_eq!(
        clan.try_apply(&0, &Action::Nothing),
        Err(Ok(Error::Binding))
    );
}

#[test]
fn joining_and_leaving_are_announced() {
    use soroban_sdk::testutils::Events;
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let who = Address::generate(&s.env);
    s.clan.invite(&f, &who);
    assert_eq!(s.env.events().all().events().len(), 1);
    s.clan.accept(&who, &1);
    assert_eq!(s.env.events().all().events().len(), 1);
    s.clan.declare(&who, &ROLE_PARTNER);
    assert_eq!(s.env.events().all().events().len(), 1);
    s.clan.leave(&who);
    assert_eq!(s.env.events().all().events().len(), 1);
}

/// Writes the events of a clan's life as the RPC would give them, so the Go
/// decoder is tested on what the contracts really emit. Run
/// `WRITE_FIXTURES=1 cargo test events_fixture` to write the file.
#[test]
fn events_fixture() {
    use soroban_sdk::testutils::Events;
    use soroban_sdk::xdr::{ContractEventBody, Limits, WriteXdr};
    let s = setup(3);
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
    let f = s.founders.get_unchecked(0);
    let who = Address::generate(&s.env);
    s.clan.invite(&f, &who);
    take("invite");
    s.clan.accept(&who, &1);
    take("accept");
    s.clan.declare(&who, &ROLE_PARTNER);
    take("declare");
    s.clan.leave(&who);
    take("leave");
    let other = Address::generate(&s.env);
    s.clan.invite(&f, &other);
    s.clan.withdraw(&f, &other);
    take("withdraw");
    let people = all(&s);
    let act = Action::GrantRole(ROLE_OPERATOR, people[1].clone());
    let id = decide(&s, "rule", &act, &people, 0);
    s.clan.apply(&id, &act);
    take("apply");
    let act = Action::Charter(bytes(&s.env, 77));
    let id = decide(&s, "heavy", &act, &people, 0);
    s.clan.apply(&id, &act);
    take("charter");
    if std::env::var("WRITE_FIXTURES").is_ok() {
        std::fs::create_dir_all("testdata").unwrap();
        let body = std::format!("[\n{}\n]\n", out.join(",\n"));
        std::fs::write("testdata/events.json", body).unwrap();
    }
    assert!(out.len() >= 6);
}

/// Six members, as the first clan would have: what the operator bonus does
/// to the weights, and that nothing in the contract limits it.
#[test]
fn six_members_and_the_operator_bonus() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let mut people: std::vec::Vec<Address> = s.founders.iter().collect();
    for _ in 0..3 {
        people.push(admit(&s, &f));
    }
    // they joined in the same second; a proposal needs a later one
    s.env.ledger().set_timestamp(10);
    assert_eq!(s.clan.member_count(), 6);
    assert_eq!(s.clan.total_weight(), 6);
    // the first operator, and a bonus of 1: weight 2, total 7
    let op = people[3].clone();
    let grant = Action::GrantRole(ROLE_OPERATOR, op.clone());
    let id = decide(&s, "rule", &grant, &people, 0);
    s.clan.apply(&id, &grant);
    assert_eq!(s.clan.weight(&op), 1);
    let bonus = Action::SetRoleWeight(ROLE_OPERATOR, 2);
    let id = decide(&s, "heavy", &bonus, &people, 0);
    s.clan.apply(&id, &bonus);
    assert_eq!(s.clan.weight(&op), 2);
    assert_eq!(s.clan.total_weight(), 7);
    // a second and third operator: nothing refuses it, and the three
    // operators then hold 6 of 9, two thirds of the whole weight
    for who in [&people[4], &people[5]] {
        let grant = Action::GrantRole(ROLE_OPERATOR, who.clone());
        let id = decide(&s, "rule", &grant, &people, 0);
        s.clan.apply(&id, &grant);
    }
    assert_eq!(s.clan.total_weight(), 9);
    let held: u32 = people[3..].iter().map(|p| s.clan.weight(p)).sum();
    assert_eq!(held, 6);
}

/// The first clan's weights by role: partner 8, operator 5, agent 3.
#[test]
fn roles_weigh_what_the_clan_set() {
    let s = setup(3);
    let f = s.founders.get_unchecked(0);
    let mut people: std::vec::Vec<Address> = s.founders.iter().collect();
    for _ in 0..3 {
        people.push(admit(&s, &f));
    }
    s.env.ledger().set_timestamp(10);
    let set = |role: u32, weight: u32| {
        let act = Action::SetRoleWeight(role, weight);
        let id = decide(&s, "heavy", &act, &people, 0);
        s.clan.apply(&id, &act);
    };
    let grant = |role: u32, who: &Address, kind: &str| {
        let act = Action::GrantRole(role, who.clone());
        let id = decide(&s, kind, &act, &people, 0);
        s.clan.apply(&id, &act);
    };
    assert_eq!(s.clan.total_weight(), 6);
    // a weight with nobody holding the role changes nothing
    set(ROLE_PARTNER, 8);
    set(ROLE_AGENT, 3);
    set(ROLE_OPERATOR, 5);
    assert_eq!(s.clan.total_weight(), 6);
    assert_eq!(s.clan.role_weight(&ROLE_PARTNER), 8);
    // a role a member declares weighs nothing
    s.clan.declare(&people[4], &ROLE_PARTNER);
    assert_eq!(s.clan.weight(&people[4]), 1);
    // given by decision it weighs what was set: 8 + 8 + 8 + 3 + 3 + 5
    for p in &people[..3] {
        grant(ROLE_PARTNER, p, "heavy");
    }
    grant(ROLE_AGENT, &people[3], "heavy");
    grant(ROLE_AGENT, &people[4], "heavy");
    grant(ROLE_OPERATOR, &people[5], "rule");
    let w: std::vec::Vec<u32> =
        people.iter().map(|p| s.clan.weight(p)).collect();
    assert_eq!(w, std::vec![8, 8, 8, 3, 3, 5]);
    assert_eq!(s.clan.total_weight(), 35);
    // one role at a time
    let again = Action::GrantRole(ROLE_OPERATOR, people[0].clone());
    let id = decide(&s, "rule", &again, &people, 0);
    assert_eq!(s.clan.try_apply(&id, &again), Err(Ok(Error::HasStanding)));
    // taking it away brings the member back to 1; a member leaving takes
    // their weight out of the total
    let revoke = Action::RevokeRole(ROLE_AGENT, people[4].clone());
    let id = decide(&s, "heavy", &revoke, &people, 0);
    s.clan.apply(&id, &revoke);
    assert_eq!(s.clan.weight(&people[4]), 1);
    assert_eq!(s.clan.total_weight(), 33);
    s.clan.leave(&people[0]);
    assert_eq!(s.clan.total_weight(), 25);
    // giving up one's own role does the same
    s.clan.drop_role(&people[5], &ROLE_OPERATOR);
    assert_eq!(s.clan.weight(&people[5]), 1);
    assert_eq!(s.clan.total_weight(), 21);
}

#[test]
fn role_weights_are_bounded_and_need_the_right_kind() {
    let s = setup(3);
    let people = all(&s);
    for bad in [0u32, 101] {
        let act = Action::SetRoleWeight(ROLE_PARTNER, bad);
        let id = decide(&s, "heavy", &act, &people, 0);
        assert_eq!(s.clan.try_apply(&id, &act), Err(Ok(Error::BadRole)));
    }
    let act = Action::SetRoleWeight(8, 5);
    let id = decide(&s, "heavy", &act, &people, 0);
    assert_eq!(s.clan.try_apply(&id, &act), Err(Ok(Error::BadRole)));
    // a weight and a partner grant are heavy; as ordinary decisions refused
    let act = Action::SetRoleWeight(ROLE_PARTNER, 8);
    let id = decide(&s, "rule", &act, &people, 0);
    assert!(s.clan.try_apply(&id, &act).is_err());
    let act = Action::GrantRole(ROLE_PARTNER, people[1].clone());
    let id = decide(&s, "rule", &act, &people, 0);
    assert!(s.clan.try_apply(&id, &act).is_err());
}

#[test]
fn raising_a_role_weight_raises_the_counter_and_lowering_does_not() {
    let s = setup(3);
    let people = all(&s);
    let before = s.clan.epoch();
    let up = Action::SetRoleWeight(ROLE_PARTNER, 8);
    let id = decide(&s, "heavy", &up, &people, 0);
    s.clan.apply(&id, &up);
    assert_eq!(s.clan.epoch(), before + 1);
    let down = Action::SetRoleWeight(ROLE_PARTNER, 5);
    let id = decide(&s, "heavy", &down, &people, 0);
    s.clan.apply(&id, &down);
    assert_eq!(s.clan.epoch(), before + 1);
}
