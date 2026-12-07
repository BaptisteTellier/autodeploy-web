# Vendored from autodeploy.ps1 v2.11, autodeploy commit ae52758 (read-only copy).
# Contents: the $script:KeyClass block and Set-SeedModeDefault. Refresh this file when the
# script version or its key lists change (see TestKeyListsMatchScript).

$script:KeyClass = [ordered]@{
    ApplianceType                       = 'Common'
    Hostname                            = 'Common'
    UseDHCP                             = 'Common'
    StaticIP                            = 'Common'
    Subnet                              = 'Common'
    Gateway                             = 'Common'
    DNSServers                          = 'Common'
    VeeamAdminPassword                  = 'Common'
    VeeamAdminMfaSecretKey              = 'Common'
    VeeamAdminIsMfaEnabled              = 'Common'
    VeeamSoPassword                     = 'Common'
    VeeamSoMfaSecretKey                 = 'Common'
    VeeamSoIsMfaEnabled                 = 'Common'
    VeeamSoRecoveryToken                = 'Common'
    VeeamSoIsEnabled                    = 'Common'
    NtpServer                           = 'Common'
    NtpRunSync                          = 'Common'
    ExternalManagersInstallationEnabled = 'Common'
    ExternalManagersInstallationTimeout = 'Common'
    HighAvailabilityEnabled             = 'Common'
    HighAvailabilityTimeout             = 'Common'
    LicenseVBRTune                      = 'Common'
    LicenseFile                         = 'Common'
    VIASingleDisk                       = 'Common'
    LegacyISOPatch                      = 'Common'
    Timezone                            = 'Common'
    HostsEntries                        = 'Common'

    SourceISO                           = 'Legacy'
    OutputISO                           = 'Legacy'
    InPlace                             = 'Legacy'
    CreateBackup                        = 'Legacy'
    CleanupCFGFiles                     = 'Legacy'
    CFGOnly                             = 'Legacy'
    GrubTimeout                         = 'Legacy'
    KeyboardLayout                      = 'Legacy'
    Debug                               = 'Legacy'
    NodeExporter                        = 'Legacy'
    NodeExporterTLSEnabled              = 'Legacy'
    SyslogServer                        = 'Legacy'
    VCSPConnection                      = 'Legacy'
    VCSPUrl                             = 'Legacy'
    VCSPLogin                           = 'Legacy'
    VCSPPassword                        = 'Legacy'
    EnableIPv6                          = 'Legacy'

    SeedISO                             = 'Seed'
    InstallMode                         = 'Seed'
    MacAddress                          = 'Seed'
    InterfaceName                       = 'Seed'
    NtpStrict                           = 'Seed'
    VeeamAdminIsTempPassword            = 'Seed'
    VeeamSoIsTempPassword               = 'Seed'
    DomainAddress                       = 'Seed'
    DomainOneTimePassword               = 'Seed'
    DomainKerberosTicketBase64          = 'Seed'
    DomainComputerOU                    = 'Seed'
    Users                               = 'Seed'
}

function Set-SeedModeDefault {
    # Seed mode never inherits the legacy defaults for secrets or network values:
    # those include a published password, MFA key and recovery token, and a lab IP.
    # Only keys ABSENT from the JSON are replaced.
    param([Parameter(Mandatory)][PSCustomObject]$Config)

    $seedDefaults = [ordered]@{
        Hostname                            = ""
        VeeamAdminPassword                  = ""
        VeeamAdminMfaSecretKey              = ""
        VeeamSoPassword                     = ""
        VeeamSoMfaSecretKey                 = ""
        VeeamSoRecoveryToken                = ""
        DomainAddress                       = ""
        DomainOneTimePassword               = ""
        DomainKerberosTicketBase64          = ""
        DomainComputerOU                    = ""
        UseDHCP                             = $true
        StaticIP                            = ""
        Subnet                              = ""
        Gateway                             = ""
        MacAddress                          = ""
        InterfaceName                       = ""
        DNSServers                          = @()
        NtpServer                           = @()
        InstallMode                         = "install"
        Users                               = @()
        LicenseFile                         = ""
        VeeamAdminIsMfaEnabled              = $true
        VeeamAdminIsTempPassword            = $false
        VeeamSoIsEnabled                    = $true
        VeeamSoIsMfaEnabled                 = $true
        VeeamSoIsTempPassword               = $false
        NtpRunSync                          = $false
        NtpStrict                           = $true
        HighAvailabilityEnabled             = $false
        ExternalManagersInstallationEnabled = $false
        LicenseVBRTune                      = $false
        VIASingleDisk                       = $false
        HighAvailabilityTimeout             = 28800   # Veeam default (8 h)
        ExternalManagersInstallationTimeout = 1800    # Veeam default (30 min)
        Timezone                            = ""      # 2.11: absent = no cloud-init key (not Europe/Paris)
        HostsEntries                        = @()
    }
    $present = @($Config.PSObject.Properties.Name)
    foreach ($name in $seedDefaults.Keys) {
        if ($name -notin $present) {
            Set-Variable -Name $name -Value $seedDefaults[$name] -Scope Script
        }
    }
    # Derived only from a well-formed hostname, so a bad Hostname is reported by its own
    # check (Test-SeedInput) instead of as a bad SeedISO.
    if ('SeedISO' -notin $present -and [string]$script:Hostname -match '\A[A-Za-z0-9-]{1,63}\z') {
        $script:SeedISO = "$($script:Hostname)_seed.iso"
    }

    foreach ($name in $script:SeedBooleanKeys) {
        $value = Get-Variable -Name $name -Scope Script -ValueOnly
        Set-Variable -Name $name -Scope Script -Value (ConvertTo-StrictBoolean -Name $name -Value $value)
    }

    foreach ($name in 'HighAvailabilityTimeout', 'ExternalManagersInstallationTimeout') {
        $value = Get-Variable -Name $name -Scope Script -ValueOnly
        if ($value -is [string] -and $value -match '\A\d+\z') { $value = [int64]$value }
        if (-not ($value -is [int] -or $value -is [int64] -or $value -is [long])) {
            throw "$name must be a whole number of seconds."
        }
        Set-Variable -Name $name -Scope Script -Value ([int64]$value)
    }

    foreach ($name in 'DNSServers', 'NtpServer', 'Users') {
        $value = Get-Variable -Name $name -Scope Script -ValueOnly
        if ($null -eq $value) { $value = @() }
        elseif ($value -isnot [array]) { $value = @($value) }
        if ($name -ne 'Users') { $value = @($value | Where-Object { -not [string]::IsNullOrWhiteSpace([string]$_) }) }
        Set-Variable -Name $name -Scope Script -Value $value
    }

    Write-Log "Seed-mode defaults applied" 'Info'
}
