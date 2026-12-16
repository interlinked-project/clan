#![no_std]

mod contract;
mod error;
mod storage;
#[cfg(test)]
mod test;

pub use crate::contract::{ballot_hash, Electorate, ElectorateClient, Votes, VotesClient, ABSTAIN};
pub use crate::error::Error;
pub use crate::storage::{Ballot, Proposal, Rule, Status, Threshold};
