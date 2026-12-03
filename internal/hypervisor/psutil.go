package hypervisor

import (
	"fmt"
	"strings"
)

// psLit escapes a string for safe embedding inside a PowerShell SINGLE-QUOTED
// literal — i.e. between the quotes of '...'. In a single-quoted PS string the
// only metacharacter is the single quote itself, which is escaped by doubling
// it (”). This both prevents a value with an apostrophe from breaking the
// script (a correctness bug) and closes off PowerShell injection via values
// interpolated into '%s' slots (defence in depth — most such values are
// operator-supplied names/paths that are not otherwise quote-validated).
//
// Do NOT use this for values placed inside a double-quoted PS string ("...",
// where $ and ` are also special) or inside an @'...'@ here-string (where a
// single quote is literal and must NOT be doubled).
func psLit(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// checkWinISORef verifies that ref is "<dir>\<name>.iso", a file directly under
// the configured ISO directory (the shape UploadISO and FindISO return). The
// Windows drivers delete seed ISOs by path, so anything else is refused.
func checkWinISORef(dir, ref string) error {
	dir = strings.TrimRight(dir, `\/`)
	prefix := dir + `\`
	if dir == "" || len(ref) <= len(prefix) || !strings.EqualFold(ref[:len(prefix)], prefix) {
		return fmt.Errorf("%q is not under the ISO directory %q", ref, dir)
	}
	name := ref[len(prefix):]
	if strings.ContainsAny(name, `\/:`) || strings.Contains(name, "..") ||
		!strings.HasSuffix(strings.ToLower(name), ".iso") {
		return fmt.Errorf("%q is not an ISO file name", name)
	}
	return nil
}

// winDeleteISOScript deletes one ISO file on a Windows host, skipping reparse
// points. A file that is already gone is not an error.
func winDeleteISOScript(isoPath string) string {
	return fmt.Sprintf("\n$ErrorActionPreference = 'Stop'\n"+
		"$p = '%s'\n"+
		"if (Test-Path -LiteralPath $p) {\n"+
		"    $f = Get-Item -LiteralPath $p -Force\n"+
		"    if ($f.PSIsContainer -or ($f.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'refusing to delete a directory or reparse point' }\n"+
		"    Remove-Item -LiteralPath $p -Force\n"+
		"}\n", psLit(isoPath))
}
