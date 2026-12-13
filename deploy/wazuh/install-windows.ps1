# QDT: Wazuh-Agent installieren (Windows)
# Args: [-Group <wazuh group>]   default: "default"
# Env (script defaults): WAZUH_MANAGER={{global.wazuh_manager}} WAZUH_VERSION={{global.wazuh_version}}
#   WAZUH_REGISTRATION_PASSWORD={{global.wazuh_registration_password}} QDT_AGENT_ID={{agent.agent_id}}
# The version follows the manager (the connector keeps wazuh_version current).
param([string]$Group = "default")
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

$manager = "$env:WAZUH_MANAGER"; $version = "$env:WAZUH_VERSION"
$password = "$env:WAZUH_REGISTRATION_PASSWORD"; $agentId = "$env:QDT_AGENT_ID"
if ($manager -notmatch '^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$') { throw "WAZUH_MANAGER missing or invalid" }
if ($version -notmatch '^\d+\.\d+\.\d+$') { throw "WAZUH_VERSION missing or invalid" }
if ($Group -notmatch '^[A-Za-z0-9_.-]{1,128}$') { throw "Invalid group" }
if ($agentId -notmatch '^[A-Za-z0-9-]{1,200}$') { throw "QDT_AGENT_ID missing or invalid" }

$dir = Join-Path ${env:ProgramFiles(x86)} "ossec-agent"
$conf = Join-Path $dir "ossec.conf"

function Set-QdtLabel {
    $xml = Get-Content -Raw -LiteralPath $conf
    $label = "<label key=`"qdt.agent_id`">$agentId</label>"
    if ($xml -match [regex]::Escape($label)) { return $false }
    $xml = $xml -replace '(?s)\s*<labels>\s*<label key="qdt\.agent_id">[^<]*</label>\s*</labels>', ''
    $xml = $xml -replace '</ossec_config>', "  <labels>`r`n    $label`r`n  </labels>`r`n</ossec_config>"
    [IO.File]::WriteAllText($conf, $xml)
    return $true
}

$installed = $null
$exe = Join-Path $dir "wazuh-agent.exe"
if (Test-Path $exe) { $installed = (Get-Item $exe).VersionInfo.ProductVersion -replace '^v', '' }
$keys = Join-Path $dir "client.keys"
$registered = (Test-Path $keys) -and ((Get-Item $keys).Length -gt 0)

if ($installed -and $installed.StartsWith($version) -and $registered) {
    if (Set-QdtLabel) { Restart-Service WazuhSvc; "Label set, agent restarted." }
    "Wazuh agent $installed already installed and registered."
    exit 0
}

$msi = Join-Path $env:TEMP "wazuh-agent-$version-1.msi"
Invoke-WebRequest -UseBasicParsing -Uri "https://packages.wazuh.com/4.x/windows/wazuh-agent-$version-1.msi" -OutFile $msi
$sig = Get-AuthenticodeSignature -LiteralPath $msi
if ($sig.Status -ne "Valid" -or $sig.SignerCertificate.Subject -notmatch "Wazuh") {
    Remove-Item -LiteralPath $msi -Force
    throw "Installer signature invalid: $($sig.Status) $($sig.SignerCertificate.Subject)"
}
$msiArgs = @("/i", "`"$msi`"", "/qn", "/norestart", "WAZUH_MANAGER=$manager", "WAZUH_REGISTRATION_SERVER=$manager",
    "WAZUH_AGENT_GROUP=$Group", "WAZUH_AGENT_NAME=$env:COMPUTERNAME")
if ($password) { $msiArgs += "WAZUH_REGISTRATION_PASSWORD=$password" }
$p = Start-Process msiexec.exe -ArgumentList $msiArgs -Wait -PassThru
Remove-Item -LiteralPath $msi -Force
if ($p.ExitCode -ne 0 -and $p.ExitCode -ne 3010) { throw "msiexec failed with exit code $($p.ExitCode)" }

Set-QdtLabel | Out-Null
Set-Service WazuhSvc -StartupType Automatic
Restart-Service WazuhSvc
Start-Sleep -Seconds 10
if (-not ((Test-Path $keys) -and ((Get-Item $keys).Length -gt 0))) {
    Get-Content (Join-Path $dir "ossec.log") -Tail 15
    throw "Agent installed but not registered (see ossec.log above)."
}
"Wazuh agent $version installed and registered at $manager (group $Group)."
