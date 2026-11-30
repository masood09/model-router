package repocheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Offending samples are assembled at run time so that this file never holds a
// literal violation and the repository-wide test can scan it like any other.
func ipv4(octets ...string) string { return strings.Join(octets, ".") }

func TestScanFlagsPublicIPv4(t *testing.T) {
	content := "first line\nlisten on " + ipv4("10", "20", "30", "40") + ":8080\n"
	got := Scan("README.md", []byte(content), nil)
	want := []Finding{{File: "README.md", Line: 2, Rule: RuleIPAddress}}
	assertFindings(t, got, want)
}

func assertFindings(t *testing.T, got, want []Finding) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("findings = %v, want %v", got, want)
		}
	}
}

func TestScanAllowsLoopbackAnyAndDocumentationRanges(t *testing.T) {
	for _, addr := range []string{
		ipv4("127", "0", "0", "1"),
		ipv4("127", "8", "9", "10"),
		ipv4("0", "0", "0", "0"),
		ipv4("192", "0", "2", "17"),
		ipv4("198", "51", "100", "1"),
		ipv4("203", "0", "113", "254"),
		ipv4("300", "1", "1", "1"), // not an address: octet over 255
	} {
		if got := Scan("x", []byte("addr "+addr+"\n"), nil); len(got) != 0 {
			t.Errorf("%s flagged: %v", addr, got)
		}
	}
}

func TestScanFlagsHomeDirectoryPaths(t *testing.T) {
	content := "a\n" + "cd /" + "home/someone/src\n" + "b\n" + "open /" + "Users/someone/src\n"
	want := []Finding{
		{File: "notes.md", Line: 2, Rule: RuleHomePath},
		{File: "notes.md", Line: 4, Rule: RuleHomePath},
	}
	assertFindings(t, Scan("notes.md", []byte(content), nil), want)
}

func TestScanFlagsBannedWordsWithoutRepeatingThem(t *testing.T) {
	content := "fine\nDeployed on Gizmo-Host last week\nfine\n"
	got := Scan("docs.md", []byte(content), []string{"gizmo-host"})
	assertFindings(t, got, []Finding{{File: "docs.md", Line: 2, Rule: RuleBannedWord}})
	if s := got[0].String(); strings.Contains(strings.ToLower(s), "gizmo") {
		t.Fatalf("finding %q repeats the banned word", s)
	}
	if got := Scan("docs.md", []byte(content), nil); len(got) != 0 {
		t.Fatalf("no banned list, findings = %v", got)
	}
}

func TestScanSkipsBinaryContent(t *testing.T) {
	content := "\x00\x01PNG " + ipv4("10", "1", "1", "1") + "\n"
	if got := Scan("logo.png", []byte(content), []string{"png"}); len(got) != 0 {
		t.Fatalf("binary content flagged: %v", got)
	}
}

func TestLoadBannedWords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "banned")
	list := "# personal details\n\n  Gizmo-Host  \nexample-surname\n\t\n"
	if err := os.WriteFile(path, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadBannedWords(path)
	if err != nil {
		t.Fatalf("LoadBannedWords: %v", err)
	}
	if strings.Join(got, ",") != "Gizmo-Host,example-surname" {
		t.Fatalf("words = %q", got)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	_, err = LoadBannedWords(missing)
	if err == nil {
		t.Fatal("an unreadable list loaded without error")
	}
	// The list usually lives under a home directory, so the error must not
	// name it: a failure pasted into an issue would publish that path.
	if strings.Contains(err.Error(), missing) {
		t.Fatalf("error %q names the list's path", err)
	}
}

// Zero-padded octets still name an address, so padding must not hide one.
func TestScanReadsZeroPaddedOctets(t *testing.T) {
	padded := ipv4("010", "020", "030", "040")
	assertFindings(t, Scan("x", []byte(padded+"\n"), nil), []Finding{{File: "x", Line: 1, Rule: RuleIPAddress}})
	if got := Scan("x", []byte(ipv4("127", "000", "000", "001")+"\n"), nil); len(got) != 0 {
		t.Fatalf("padded loopback flagged: %v", got)
	}
}
