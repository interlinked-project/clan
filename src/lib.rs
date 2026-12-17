#![no_std]

#[cfg(test)]
extern crate std;

mod contract;
mod error;
mod storage;
#[cfg(test)]
mod test;

pub use crate::contract::{action_hash, Clan, ClanClient};
pub use crate::error::Error;
pub use crate::storage::{
    Action, Member, Rule, Threshold, ROLE_AGENT, ROLE_OPERATOR, ROLE_PARTNER,
};
