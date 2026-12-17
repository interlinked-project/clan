#![no_std]

#[cfg(test)]
extern crate std;

mod contract;
mod error;
mod storage;
#[cfg(test)]
mod test;

pub use crate::contract::{
    ballot_hash, order_hash, Electorate, ElectorateClient, Votes, VotesClient,
    SCALE,
};
pub use crate::error::Error;
pub use crate::storage::{Ballot, Proposal, Rule, Status, Threshold};
