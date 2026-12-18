# Runs every check for both contracts and all Go code. Stops at the first fail.
$ErrorActionPreference = 'Stop'
function Step($what, [scriptblock]$run) {
    Write-Host "== $what"
    & $run
    if ($LASTEXITCODE -ne 0) { throw "failed: $what" }
}
Set-Location $PSScriptRoot
Step 'rustfmt' { cargo fmt --all --check }
Step 'build votes (the clan tests load it)' {
    cargo build --target wasm32v1-none --release -p votes
}
Step 'rust tests, clan and votes' { cargo test --workspace }
Step 'gofmt' {
    $bad = gofmt -l .
    if ($bad) { $bad; $global:LASTEXITCODE = 1 } else { $global:LASTEXITCODE = 0 }
}
Step 'go vet' { go vet ./... }
Step 'go tests' { go test -count=1 ./... }
Write-Host 'all passed'
