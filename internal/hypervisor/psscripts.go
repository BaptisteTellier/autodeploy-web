package hypervisor

import (
	"fmt"
	"log"
	"strings"
)

// PowerShell script builders shared by the WinRM-driven backends (Hyper-V and
// VMware Workstation). They are pure functions so tests can assert on the exact
// text that is sent to the host.

// uploadStdinScript writes the base64 lines it reads on stdin to dest on the
// Windows host and prints the file length. The first batch creates (or
// truncates) dest, later batches append. dest is always the temporary
// "<name>.partial" path: the final name only appears in finalizeUploadScript,
// so an interrupted upload never leaves a truncated file under the name that
// FindISO looks for. A FileStream keeps the host from buffering the file.
func uploadStdinScript(dest string, first bool) string {
	mode := "Append"
	if first {
		mode = "Create"
	}
	return fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$dest = '%s'
$dir  = Split-Path $dest
if (-not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
$fs = [IO.File]::Open($dest, [IO.FileMode]::%s, [IO.FileAccess]::Write, [IO.FileShare]::None)
try {
    foreach ($line in $input) {
        if ($line.Length -gt 0) {
            $bytes = [Convert]::FromBase64String($line)
            $fs.Write($bytes, 0, $bytes.Length)
        }
    }
} finally { $fs.Close() }
(Get-Item -LiteralPath $dest).Length
`, psLit(dest), mode)
}

// finalizeUploadScript moves a completed "<name>.partial" upload over the final
// ISO name. -Force replaces an ISO left by an earlier deploy of the same output.
func finalizeUploadScript(partial, final string) string {
	return fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Move-Item -LiteralPath '%s' -Destination '%s' -Force
`, psLit(partial), psLit(final))
}

// partialName returns the temporary upload path for a final ISO path.
func partialName(final string) string { return final + ".partial" }

// psContainmentFuncs defines Test-UnderRoot, which reports whether a path
// resolves strictly under $root (case-insensitive, trailing separator included)
// and is not a reparse point. $root must be set before these functions run.
const psContainmentFuncs = `
function Test-UnderRoot($p) {
    if (-not $p) { return $false }
    $full = [IO.Path]::GetFullPath($p).TrimEnd('\')
    if (-not $full.StartsWith($root + '\', [System.StringComparison]::OrdinalIgnoreCase)) { return $false }
    if (Test-Path -LiteralPath $full) {
        $item = Get-Item -LiteralPath $full -Force
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { return $false }
    }
    return $true
}
`

// skippedPrefix marks a line written by a Destroy script for a path it refused
// to delete because it is outside the configured VM folder.
const skippedPrefix = "SKIPPED:"

// hypervDestroyScript hard-stops and removes a Hyper-V VM, deletes the VHDX
// files attached to it and removes its folder. Every path is deleted only when
// it resolves strictly under vmPath and is not a reparse point. A disk that
// fails the check is skipped with Write-Warning (which does not stop the
// script under $ErrorActionPreference='Stop') and reported on stdout with
// skippedPrefix so Destroy can log it.
func hypervDestroyScript(vmPath, id string) string {
	return fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$base = '%s'
$vm = Get-VM -Id '%s' -ErrorAction SilentlyContinue
if (-not $vm) { return }
$root = [IO.Path]::GetFullPath($base).TrimEnd('\')
%s
# Capture name / folder / disks BEFORE the VM object is destroyed.
$vmName = $vm.Name
$vmDir  = $vm.Path
$vhds   = @(Get-VMHardDiskDrive -VM $vm | Select-Object -ExpandProperty Path)
# Hard-stop; ignore errors if already off.
if ($vm.State -ne 'Off') {
    Stop-VM -VM $vm -TurnOff -Force -ErrorAction SilentlyContinue
}
Remove-VM -VM $vm -Force
# Delete the VHDX files, but only those inside $base.
foreach ($v in $vhds) {
    if (-not $v) { continue }
    if (-not (Test-UnderRoot $v)) {
        Write-Warning ('skipping disk outside VMPath: {0}' -f $v)
        Write-Output ('%s{0}' -f $v)
        continue
    }
    if (Test-Path -LiteralPath $v) { Remove-Item -LiteralPath $v -Force -ErrorAction SilentlyContinue }
}
# Remove a folder only when it is STRICTLY inside $base (never the shared VMPath
# root — protects older flat-layout VMs). Retry briefly: vmms may still hold
# file locks for a moment right after Remove-VM.
function Remove-VMFolder($p) {
    if (-not (Test-UnderRoot $p)) { return }
    $full = [IO.Path]::GetFullPath($p).TrimEnd('\')
    for ($i = 0; $i -lt 5 -and (Test-Path -LiteralPath $full); $i++) {
        try { Remove-Item -LiteralPath $full -Recurse -Force -ErrorAction Stop; break }
        catch { Start-Sleep -Milliseconds 500 }
    }
}
# Both the path Hyper-V reports and the folder we create at <base>\<name>.
Remove-VMFolder $vmDir
Remove-VMFolder (Join-Path $base $vmName)
`, psLit(vmPath), psLit(id), psContainmentFuncs, skippedPrefix)
}

// workstationDestroyScript deletes a Workstation VM with vmrun deleteVM and
// removes its folder. Before anything is deleted, the folder that holds the
// .vmx must resolve strictly under base and must not be a reparse point;
// otherwise the script throws and nothing is deleted.
func workstationDestroyScript(vmrun, vmx, base string) string {
	return fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath('%s').TrimEnd('\')
%s
$vmx = '%s'
$dir = Split-Path -Parent ([IO.Path]::GetFullPath($vmx))
if (-not (Test-UnderRoot $dir)) { throw ('refusing to delete VM outside VMBaseDir: {0}' -f $vmx) }
& '%s' -T ws deleteVM $vmx
if (Test-Path -LiteralPath $dir) {
    Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
}
`, psLit(base), psContainmentFuncs, psLit(vmx), psLit(vmrun))
}

// logSkipped logs every skippedPrefix line found in a Destroy script's output.
func logSkipped(backend, vmID, out string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, skippedPrefix) {
			log.Printf("%s: Destroy VM %s: skipped disk outside the VM folder: %s",
				backend, vmID, strings.TrimSpace(strings.TrimPrefix(line, skippedPrefix)))
		}
	}
}
