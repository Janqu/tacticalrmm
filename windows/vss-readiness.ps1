<#
.SYNOPSIS
Prueft, ob dieser Rechner die Backup-Faehigkeit backup_vss erfuellen kann, und
behebt die behebbaren Ursachen.

.DESCRIPTION
Das RMM verweigert einen Lauf mit vss_mode=required, wenn der Agent auf
{"func":"backup_capabilities"} nicht backup_vss=true meldet
(api/go/internal/httpapi/backup_vss.go). Der Agent meldet true genau dann, wenn
diskshadow.exe vorhanden ist (agent/backup_vss_windows.go). diskshadow.exe ist
eine Windows-Server-Komponente und laesst sich auf Windows 10/11 nicht
nachinstallieren -- dort hilft kein Agent-Update.

Ohne -Apply wird nichts veraendert. -Apply startet bzw. entsperrt nur die
VSS-Dienste und den Agent-Dienst. Schattenspeicher-Grenzen werden nie
veraendert, weil das vorhandene Schattenkopien verwerfen kann.

.PARAMETER Apply
Behebbare Ursachen beheben: VSS und swprv von Disabled auf Manual setzen,
gestoppte Dienste starten, gestoppten Agent-Dienst starten.

.PARAMETER TestSnapshot
Eine Testschattenkopie anlegen und sofort wieder entfernen. Auf Server ueber
diskshadow, auf Client-Windows ueber Win32_ShadowCopy.

.PARAMETER Json
Ergebnis als eine Zeile JSON ausgeben (fuer Script Manager / Sammler).

.PARAMETER SelfTest
Nur die Bewertungslogik gegen synthetische Eingaben pruefen. Laeuft auf jedem
PowerShell, auch ohne Windows.

.OUTPUTS
Exitcode 0 = faehig, 1 = behebbar (siehe fix), 2 = auf dieser Windows-Edition
nicht erreichbar, 3 = Pruefung selbst fehlgeschlagen.
#>
[CmdletBinding()]
param(
    [switch]$Apply,
    [switch]$TestSnapshot,
    [switch]$Json,
    [switch]$SelfTest
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

# Reine Bewertung, damit sie ohne Windows pruefbar bleibt. Reihenfolge ist
# Absicht: die Windows-Edition entscheidet, ob ueberhaupt etwas zu tun ist.
function Get-VssVerdict {
    param(
        [bool]$DiskshadowPresent,
        [bool]$PowerShellPresent,   # Windows PowerShell fuer Win32_ShadowCopy
        [int]$ProductType,          # 1 = Workstation, 2/3 = Server
        [string]$AgentServiceState, # '' = Dienst nicht vorhanden
        [string]$VssStartMode,
        [string]$VssState,
        [string]$SwprvStartMode
    )
    $requester = 'none'
    if ($DiskshadowPresent) { $requester = 'diskshadow' } elseif ($PowerShellPresent) { $requester = 'powershell' }
    if ($requester -eq 'none') {
        return [pscustomobject]@{
            Capable = $false
            Exit    = 2
            Cause   = 'no-requester'
            Message = 'Weder diskshadow.exe noch Windows PowerShell vorhanden; der Agent kann keine Schattenkopie anlegen.'
            Fix     = 'Windows PowerShell 5.1 wiederherstellen oder das Profil auf ein anderes Geraet legen.'
        }
    }
    if ($VssStartMode -eq 'Disabled' -or $SwprvStartMode -eq 'Disabled') {
        return [pscustomobject]@{
            Capable = $false
            Exit    = 1
            Cause   = 'vss-service-disabled'
            Message = 'VSS oder swprv ist deaktiviert; diskshadow kann keinen Snapshot anlegen.'
            Fix     = 'Dieses Skript mit -Apply ausfuehren (setzt beide Dienste auf Manual).'
        }
    }
    if ($AgentServiceState -eq '') {
        return [pscustomobject]@{
            Capable = $false
            Exit    = 1
            Cause   = 'agent-missing'
            Message = 'Der Dienst tacticalrmm ist nicht installiert; ohne Agent gibt es keine Faehigkeitsmeldung.'
            Fix     = 'Agent aus dem RMM installieren (Agenten -> Agent installieren, Installations-Token).'
        }
    }
    if ($AgentServiceState -ne 'Running') {
        return [pscustomobject]@{
            Capable = $false
            Exit    = 1
            Cause   = 'agent-stopped'
            Message = "Der Dienst tacticalrmm laeuft nicht (Status: $AgentServiceState); die Faehigkeitsabfrage bleibt unbeantwortet."
            Fix     = 'Dieses Skript mit -Apply ausfuehren oder den Dienst starten.'
        }
    }
    if ($requester -eq 'powershell') {
        $fix = 'Agent-Build mit Win32_ShadowCopy-Pfad verwenden; danach laeuft vss_mode=required ohne weitere Schritte. Meldet das RMM danach weiter 409, ist der Agent aelter als dieser Pfad.'
        if ($ProductType -ne 1) {
            $fix += ' Auf einer Server-Edition sollte diskshadow.exe vorhanden sein: Systemdateien pruefen (DISM /Online /Cleanup-Image /RestoreHealth; sfc /scannow).'
        }
        return [pscustomobject]@{
            Capable = $false
            Exit    = 1
            Cause   = 'shadow-via-powershell'
            Message = 'diskshadow.exe fehlt. Auf Windows 10/11 ist das normal, denn es ist eine Server-Komponente; VSS bleibt ueber Win32_ShadowCopy nutzbar.'
            Fix     = $fix
        }
    }
    return [pscustomobject]@{
        Capable = $true
        Exit    = 0
        Cause   = 'ok'
        Message = 'diskshadow.exe vorhanden, VSS-Dienste nutzbar, Agent-Dienst laeuft.'
        Fix     = 'Meldet das RMM weiter 409, ist der Agent-Build zu alt fuer backup_capabilities: Agent aktualisieren (Agenten -> Agents aktualisieren).'
    }
}

function Invoke-SelfTest {
    $cases = @(
        @{ Name = 'Client ohne diskshadow';  Args = @{ DiskshadowPresent = $false; PowerShellPresent = $true;  ProductType = 1; AgentServiceState = 'Running'; VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'shadow-via-powershell'; Exit = 1 },
        @{ Name = 'Server ohne diskshadow';  Args = @{ DiskshadowPresent = $false; PowerShellPresent = $true;  ProductType = 3; AgentServiceState = 'Running'; VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'shadow-via-powershell'; Exit = 1 },
        @{ Name = 'Kein Requester';          Args = @{ DiskshadowPresent = $false; PowerShellPresent = $false; ProductType = 1; AgentServiceState = 'Running'; VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'no-requester'; Exit = 2 },
        @{ Name = 'VSS deaktiviert';         Args = @{ DiskshadowPresent = $true;  PowerShellPresent = $true;  ProductType = 3; AgentServiceState = 'Running'; VssStartMode = 'Disabled'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'vss-service-disabled'; Exit = 1 },
        @{ Name = 'swprv deaktiviert';       Args = @{ DiskshadowPresent = $true;  PowerShellPresent = $true;  ProductType = 3; AgentServiceState = 'Running'; VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Disabled' }; Cause = 'vss-service-disabled'; Exit = 1 },
        @{ Name = 'Agent fehlt';             Args = @{ DiskshadowPresent = $true;  PowerShellPresent = $true;  ProductType = 3; AgentServiceState = '';        VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'agent-missing'; Exit = 1 },
        @{ Name = 'Agent gestoppt';          Args = @{ DiskshadowPresent = $true;  PowerShellPresent = $true;  ProductType = 3; AgentServiceState = 'Stopped'; VssStartMode = 'Manual'; VssState = 'Stopped'; SwprvStartMode = 'Manual' }; Cause = 'agent-stopped'; Exit = 1 },
        @{ Name = 'Server bereit';           Args = @{ DiskshadowPresent = $true;  PowerShellPresent = $true;  ProductType = 3; AgentServiceState = 'Running'; VssStartMode = 'Manual'; VssState = 'Running'; SwprvStartMode = 'Manual' }; Cause = 'ok'; Exit = 0 }
    )
    $failed = 0
    foreach ($case in $cases) {
        $arguments = $case.Args
        $verdict = Get-VssVerdict @arguments
        if ($verdict.Cause -ne $case.Cause -or $verdict.Exit -ne $case.Exit) {
            Write-Host ("FAIL {0}: Cause={1} Exit={2}" -f $case.Name, $verdict.Cause, $verdict.Exit)
            $failed++
        } else {
            Write-Host ("ok   {0}: {1}" -f $case.Name, $verdict.Cause)
        }
    }
    if ($failed -gt 0) { Write-Host "$failed Faelle fehlgeschlagen."; return 1 }
    Write-Host ("{0} Faelle bestanden." -f $cases.Count)
    return 0
}

if ($SelfTest) { exit (Invoke-SelfTest) }

if ($env:OS -ne 'Windows_NT') {
    [Console]::Error.WriteLine('Dieses Skript laeuft nur auf Windows. Fuer die Bewertungslogik: -SelfTest.')
    exit 3
}

function Get-ServiceFacts {
    param([string]$Name)
    $svc = Get-CimInstance Win32_Service -Filter "Name='$Name'" -ErrorAction SilentlyContinue
    if ($null -eq $svc) { return [pscustomobject]@{ Present = $false; State = ''; StartMode = '' } }
    [pscustomobject]@{ Present = $true; State = $svc.State; StartMode = $svc.StartMode }
}

function Resolve-Diskshadow {
    # 32-Bit-Agenten auf 64-Bit-Windows muessen den nativen Requester nehmen;
    # dieselbe Reihenfolge wie agent/backup_vss_windows.go.
    foreach ($candidate in @(
        (Join-Path $env:SystemRoot 'Sysnative\diskshadow.exe'),
        (Join-Path $env:SystemRoot 'System32\diskshadow.exe')
    )) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    }
    return ''
}

function Resolve-WindowsPowerShell {
    # Der Agent ruft powershell.exe; pwsh 7 zaehlt hier nicht.
    foreach ($candidate in @(
        (Join-Path $env:SystemRoot 'Sysnative\WindowsPowerShell\v1.0\powershell.exe'),
        (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe')
    )) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    }
    return ''
}

function Get-AgentVersion {
    $exe = Join-Path ${env:ProgramFiles} 'TacticalAgent\tacticalrmm.exe'
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { return '' }
    try { return (& $exe -version 2>&1 | Select-Object -First 1).ToString().Trim() } catch { return '' }
}

try {
    $os = Get-CimInstance Win32_OperatingSystem
    $diskshadow = Resolve-Diskshadow
    $windowsPowerShell = Resolve-WindowsPowerShell
    $vss = Get-ServiceFacts -Name 'VSS'
    $swprv = Get-ServiceFacts -Name 'swprv'
    $agent = Get-ServiceFacts -Name 'tacticalrmm'

    if ($Apply) {
        foreach ($name in @('VSS', 'swprv')) {
            $facts = Get-ServiceFacts -Name $name
            if ($facts.Present -and $facts.StartMode -eq 'Disabled') {
                Set-Service -Name $name -StartupType Manual
                Write-Host "geaendert: Dienst $name von Disabled auf Manual gesetzt."
            }
        }
        if ($agent.Present -and $agent.State -ne 'Running') {
            Start-Service -Name 'tacticalrmm'
            Write-Host 'geaendert: Dienst tacticalrmm gestartet.'
        }
        $vss = Get-ServiceFacts -Name 'VSS'
        $swprv = Get-ServiceFacts -Name 'swprv'
        $agent = Get-ServiceFacts -Name 'tacticalrmm'
    }

    $agentState = ''
    if ($agent.Present) { $agentState = $agent.State }
    $verdict = Get-VssVerdict -DiskshadowPresent ([bool]$diskshadow) -PowerShellPresent ([bool]$windowsPowerShell) -ProductType ([int]$os.ProductType) `
        -AgentServiceState $agentState -VssStartMode $vss.StartMode -VssState $vss.State -SwprvStartMode $swprv.StartMode

    $writersFailed = @()
    $shadowStorage = ''
    if ($diskshadow) {
        # vssadmin braucht erhoehte Rechte; ohne sie bleiben beide Werte leer.
        try {
            $writersFailed = @(vssadmin list writers 2>$null | Select-String -SimpleMatch 'Letzter Fehler', 'Last error' |
                Where-Object { $_.Line -notmatch 'Kein Fehler|No error' } | ForEach-Object { $_.Line.Trim() })
            $shadowStorage = (@(vssadmin list shadowstorage 2>$null) -join ' ').Trim()
        } catch { }
    }

    $snapshotTest = 'nicht ausgefuehrt'
    if ($TestSnapshot -and $diskshadow) {
        $script = [System.IO.Path]::GetTempFileName() + '.dsh'
        $drive = ($env:SystemDrive + '\')
        @("set context volatile", "begin backup", "add volume $drive", "create", "end backup") | Set-Content -LiteralPath $script -Encoding ASCII
        try {
            $output = & $diskshadow /s $script 2>&1
            $snapshotTest = if ($LASTEXITCODE -eq 0) { 'erfolgreich (volatile, automatisch verworfen)' } else { "fehlgeschlagen: $($output | Select-Object -Last 1)" }
        } catch {
            $snapshotTest = "fehlgeschlagen: $($_.Exception.Message)"
        } finally {
            Remove-Item -LiteralPath $script -ErrorAction SilentlyContinue
        }
    } elseif ($TestSnapshot) {
        $snapshotTest = 'uebersprungen: ohne diskshadow.exe nicht moeglich'
    }

    $agentServiceLabel = 'nicht installiert'
    if ($agent.Present) { $agentServiceLabel = $agent.State }

    $result = [ordered]@{
        windows        = $os.Caption
        build          = $os.Version
        product_type   = [int]$os.ProductType
        diskshadow     = $diskshadow
        powershell     = $windowsPowerShell
        vss_service    = "$($vss.State)/$($vss.StartMode)"
        swprv_service  = "$($swprv.State)/$($swprv.StartMode)"
        agent_service  = $agentServiceLabel
        agent_version  = Get-AgentVersion
        failed_writers = $writersFailed
        shadowstorage  = $shadowStorage
        snapshot_test  = $snapshotTest
        backup_vss     = $verdict.Capable
        cause          = $verdict.Cause
        message        = $verdict.Message
        fix            = $verdict.Fix
    }

    if ($Json) {
        [pscustomobject]$result | ConvertTo-Json -Compress -Depth 4
    } else {
        foreach ($key in $result.Keys) {
            $value = $result[$key]
            if ($value -is [array]) { $value = if ($value.Count) { $value -join ' | ' } else { '-' } }
            if ("$value" -eq '') { $value = '-' }
            Write-Host ("{0,-15}{1}" -f $key, $value)
        }
    }
    exit $verdict.Exit
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 3
}
