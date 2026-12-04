<#
.SYNOPSIS
    Read-only probe of the Veeam Host Management (HMC) public API (stage 0 lab test).

.DESCRIPTION
    Calls every GET endpoint of /api/public/v1 that returns JSON (downloads are skipped)
    and writes the status code and a truncated body for each one to a report file.
    No write call (PUT/POST/DELETE) is made.

    The API key is read from a file and is never printed or written to the report.

.PARAMETER Target
    Appliance address, e.g. 192.0.2.10

.PARAMETER KeyFile
    File holding only the API key (vhmk_...). Default: $HOME\.autodeploy\hmc-test-key.txt

.EXAMPLE
    pwsh -File scripts/hmc-probe.ps1 -Target 192.0.2.10
#>
param(
    [Parameter(Mandatory)] [string] $Target,
    [string] $KeyFile = (Join-Path $HOME '.autodeploy\hmc-test-key.txt'),
    [int]    $Port = 10443,
    [string] $OutFile = (Join-Path $PWD "hmc-probe-$($Target -replace '[^\w.-]','_').md"),
    [int]    $MaxBody = 1500
)

$ErrorActionPreference = 'Stop'
if (-not (Test-Path $KeyFile)) { throw "Key file not found: $KeyFile" }
$key = (Get-Content -Raw $KeyFile).Trim()
if ($key -notmatch '^vhmk_') { throw "Key file does not start with 'vhmk_'." }

$base = "https://${Target}:$Port"
$headers = @{ Authorization = "Bearer $key"; Accept = 'application/json' }

# Read-only JSON endpoints from the 13.2 spec. Downloads (events/export,
# supportBundles/{id}/content, logs/hardware/file) are skipped on purpose.
$paths = @(
    'appliance', 'appliance/version', 'appliance/hostname', 'appliance/status',
    'appliance/components?offset=0&limit=50', 'appliance/domain',
    'keys/self',
    'users/password/maxAge',
    'time', 'time/ntp', 'time/ntp/status', 'time/timezones',
    'network/connections', 'network/adapters', 'network/dnsSearchDomains',
    'security/webCertificate', 'security/webCertificate/fingerprint',
    'security/sshHostKeys', 'security/trustedCertificates?offset=0&limit=50',
    'services?offset=0&limit=100', 'services/ssh', 'services/ssh/approval',
    'monitoring/resourceUsage', 'monitoring/volumes', 'monitoring/syslog', 'monitoring/nodeExporter',
    'storage/devices', 'storage/encryptedDevices', 'storage/hostIdentifiers', 'storage/fcAdapters',
    'events?offset=0&limit=20', 'tasks', 'supportBundles', 'logs/hardware/task'
)

$report = [System.Collections.Generic.List[string]]::new()
$report.Add("# HMC probe of $Target ($(Get-Date -Format s))`n")

foreach ($p in $paths) {
    $url = "$base/api/public/v1/$p"
    try {
        $r = Invoke-WebRequest -Uri $url -Headers $headers -SkipCertificateCheck -TimeoutSec 30
        $code = [int]$r.StatusCode; $body = $r.Content
    } catch {
        $resp = $_.Exception.Response
        $code = if ($resp) { [int]$resp.StatusCode } else { 0 }
        $body = if ($_.ErrorDetails.Message) { $_.ErrorDetails.Message } else { $_.Exception.Message }
    }
    if ($body -and $body.Length -gt $MaxBody) { $body = $body.Substring(0, $MaxBody) + ' ...[truncated]' }
    if ($key -and $body) { $body = $body.Replace($key, '<redacted>') }
    Write-Host ("{0,3}  GET {1}" -f $code, $p)
    $report.Add("## GET $p -> $code`n``````json`n$body`n```````n")
}

$report | Set-Content -Path $OutFile -Encoding utf8
Write-Host "`nReport written to $OutFile"
