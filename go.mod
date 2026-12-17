module github.com/interlinked-project/clan

go 1.25

require (
	github.com/interlinked-project/votes v0.0.0
	github.com/stellar/go v0.0.0-20251113110825-d9bbe0f80269
)

require (
	github.com/klauspost/compress v1.17.6 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/stellar/go-xdr v0.0.0-20231122183749-b53fb00bcac2 // indirect
	golang.org/x/exp v0.0.0-20231006140011-7918f672742d // indirect
)

// While the votes module is not published, build against the folder beside
// this one. Drop this line once a version of votes is tagged.
replace github.com/interlinked-project/votes => ../votes
