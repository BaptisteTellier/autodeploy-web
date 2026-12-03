package hypervisor

import (
	"strings"
	"testing"
)

// These tests check that the destructive and upload scripts are generated with
// their guards. Whether the guards behave correctly on a real Windows host is
// checked by the lab rows of the design's verification table.

func TestHypervDestroyScriptGuardsDisks(t *testing.T) {
	s := hypervDestroyScript(`D:\VMs`, "1234-guid")
	guard := strings.Index(s, "function Test-UnderRoot")
	if guard < 0 {
		t.Fatalf("Test-UnderRoot guard missing:\n%s", s)
	}
	for _, want := range []string{
		"[IO.Path]::GetFullPath",
		"OrdinalIgnoreCase",
		"ReparsePoint",
		"if (-not (Test-UnderRoot $v))",
		"Write-Warning",
		skippedPrefix,
		"if (-not (Test-UnderRoot $p)) { return }",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("destroy script missing %q", want)
		}
	}
	// No deletion may appear before the guard is defined.
	if i := strings.Index(s, "Remove-Item"); i >= 0 && i < guard {
		t.Errorf("Remove-Item appears before the containment guard")
	}
	// The per-disk check must come before the disk Remove-Item.
	check := strings.Index(s, "if (-not (Test-UnderRoot $v))")
	rm := strings.Index(s, "Remove-Item -LiteralPath $v")
	if check < 0 || rm < 0 || check > rm {
		t.Errorf("disk containment check must precede the disk Remove-Item (check=%d rm=%d)", check, rm)
	}
	if !strings.Contains(s, `$base = 'D:\VMs'`) || !strings.Contains(s, "Get-VM -Id '1234-guid'") {
		t.Errorf("destroy script does not embed its parameters:\n%s", s)
	}
}

func TestHypervDestroyScriptEscapesParams(t *testing.T) {
	s := hypervDestroyScript(`D:\it's`, "x'y")
	if !strings.Contains(s, `'D:\it''s'`) || !strings.Contains(s, `'x''y'`) {
		t.Errorf("parameters not escaped with psLit:\n%s", s)
	}
}

func TestWorkstationDestroyScriptChecksBeforeDelete(t *testing.T) {
	s := workstationDestroyScript(`C:\Program Files\VMware\vmrun.exe`, `D:\WS\vm1\vm1.vmx`, `D:\WS`)
	guard := strings.Index(s, "if (-not (Test-UnderRoot $dir)) { throw")
	del := strings.Index(s, "deleteVM")
	rm := strings.Index(s, "Remove-Item")
	if guard < 0 {
		t.Fatalf("containment throw missing:\n%s", s)
	}
	if del < 0 || guard > del {
		t.Errorf("containment check must precede vmrun deleteVM (guard=%d deleteVM=%d)", guard, del)
	}
	if rm < 0 || guard > rm {
		t.Errorf("containment check must precede Remove-Item (guard=%d rm=%d)", guard, rm)
	}
	for _, want := range []string{"ReparsePoint", "OrdinalIgnoreCase", `GetFullPath('D:\WS')`} {
		if !strings.Contains(s, want) {
			t.Errorf("workstation destroy script missing %q", want)
		}
	}
}

func TestUploadScriptsFinalNameOnlyInFinalize(t *testing.T) {
	final := `D:\ISO\vsa.iso`
	partial := partialName(final)
	if partial != `D:\ISO\vsa.iso.partial` {
		t.Fatalf("partialName = %q", partial)
	}
	for _, first := range []bool{true, false} {
		s := uploadStdinScript(partial, first)
		if !strings.Contains(s, "'"+partial+"'") {
			t.Errorf("upload script (first=%v) does not write the partial file:\n%s", first, s)
		}
		if strings.Contains(s, "'"+final+"'") {
			t.Errorf("upload script (first=%v) references the final name:\n%s", first, s)
		}
		if !strings.Contains(s, "$input") {
			t.Errorf("upload script (first=%v) must read its data from stdin:\n%s", first, s)
		}
	}
	if !strings.Contains(uploadStdinScript(partial, true), "FileMode]::Create") {
		t.Errorf("first batch must create/truncate the partial file")
	}
	if !strings.Contains(uploadStdinScript(partial, false), "FileMode]::Append") {
		t.Errorf("later batches must append")
	}
	f := finalizeUploadScript(partial, final)
	for _, want := range []string{"Move-Item", "-LiteralPath '" + partial + "'", "-Destination '" + final + "'", "-Force"} {
		if !strings.Contains(f, want) {
			t.Errorf("finalize script missing %q:\n%s", want, f)
		}
	}
}
