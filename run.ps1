param([string]$Config = "gateway.json", [switch]$Test)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    if ($Test) {
        & go test -timeout 45s ./...
    } else {
        & go run . -config $Config
    }
    if ($LASTEXITCODE -ne 0) { throw "P25DataGateway exit $LASTEXITCODE" }
} finally {
    Pop-Location
}
