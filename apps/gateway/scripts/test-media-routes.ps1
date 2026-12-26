# PowerShell 7. Only a new, throwaway PostgreSQL instance on loopback is used.
[CmdletBinding()]
param([ValidateRange(1,500)][int[]]$Calls = @(100,250,500),[switch]$Mixed,[switch]$SqlOnly)
$ErrorActionPreference='Stop'
$name='route-lab-'+[guid]::NewGuid().ToString('N')
$original=@{}
foreach($key in 'POSTGRES_PASSWORD','ROUTE_LAB_DSN','ROUTE_LAB_CALLS','ROUTE_LAB_MIXED') {
    $original[$key]=[Environment]::GetEnvironmentVariable($key)
}
function Invoke-RouteSql([string]$Query) {
    $Query | docker exec -i $name psql -X -U postgres -v ON_ERROR_STOP=1 -q
    if($LASTEXITCODE) {throw 'PostgreSQL test failed'}
}
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:POSTGRES_PASSWORD=[guid]::NewGuid().ToString('N')
    $cid=docker run --rm -d --name $name --memory=2g --cpus=4 -p 127.0.0.1::5432 --env POSTGRES_PASSWORD --tmpfs /var/lib/postgresql/data:rw,size=1g postgres:15-alpine
    if ($LASTEXITCODE -or !$cid){throw 'Cannot start isolated PostgreSQL'}
    foreach($i in 1..60){
        docker exec $name pg_isready -h 127.0.0.1 -U postgres -q
        if(!$LASTEXITCODE){break}
        Start-Sleep -Milliseconds 500
    }
    if($LASTEXITCODE){throw 'Database did not become ready'}
    Invoke-RouteSql (Get-Content -Raw schema/bootstrap-baseline.sql)
    Invoke-RouteSql @'
CREATE TABLE route_lab_only(enabled boolean);
INSERT INTO route_lab_only VALUES (true);
DO $$ BEGIN EXECUTE format('CREATE TABLE call_payloads_%s PARTITION OF call_payloads FOR VALUES FROM (%L) TO (%L)',to_char(now(),'YYYY_MM'),date_trunc('month',now()),date_trunc('month',now())+interval '1 month'); END $$;
CREATE TABLE call_payloads_lab PARTITION OF call_payloads DEFAULT;
CREATE TABLE call_events_lab PARTITION OF call_events DEFAULT;
'@
    Get-ChildItem migrations -Filter '*.sql' | Where-Object Name -Match '^(202602160001|2026122[1-6])' | Sort-Object Name | ForEach-Object {
        Invoke-RouteSql ((Get-Content -Raw $_.FullName).Split('-- +goose Down')[0])
    }
    Invoke-RouteSql (Get-Content -Raw internal/api/media_routes_test.sql)
    Write-Output 'Media route SQL assertions passed'
    if(!$SqlOnly) {
        $port=(docker port $name 5432/tcp).Split(':')[-1]
        $env:ROUTE_LAB_DSN="postgres://postgres:$($env:POSTGRES_PASSWORD)@127.0.0.1:$port/postgres?sslmode=disable"
        $env:ROUTE_LAB_MIXED=[int]$Mixed.IsPresent
        foreach($n in $Calls){
            Invoke-RouteSql (Get-Content -Raw scripts/route-lab-seed.sql)
            $env:ROUTE_LAB_CALLS=$n
            go test -count=1 -tags routelab -run '^TestRouteLab$' -timeout 4m -v ./internal/api |
                Select-String 'ROUTELAB |FAIL|PASS|route_load_test.go:|panic:|ERROR:'
            if($LASTEXITCODE){throw "Media load test failed for $n calls"}
        }
    }
} finally {
    if($cid){ docker stop $name | Out-Null }
    foreach ($key in $original.Keys){ [Environment]::SetEnvironmentVariable($key,$original[$key]) }
    Pop-Location
}
