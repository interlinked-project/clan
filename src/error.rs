use soroban_sdk::contracterror;

#[contracterror]
#[derive(Copy, Clone, Eq, PartialEq, Debug)]
pub enum Error {
    /// Fewer than three founders, or the same one twice.
    BadFounders = 0,
    /// The address is not a member.
    NotMember = 1,
    /// The address is a member already.
    AlreadyMember = 2,
    /// The sponsor has two open invitations already.
    TooManyInvites = 3,
    /// There is no such invitation.
    NoInvite = 4,
    /// An invitation for this account is open already.
    InviteOpen = 5,
    /// The charter version signed is not the current one.
    WrongCharter = 6,
    /// This role cannot be declared by the member.
    BadRole = 7,
    /// The voting contract is bound already, or not yet.
    Binding = 8,
    /// The sponsor is no longer a member.
    SponsorGone = 9,
    /// The member already holds a role that carries weight; one at a time.
    HasStanding = 10,
    /// The member does not hold that role.
    NoStanding = 11,
}
