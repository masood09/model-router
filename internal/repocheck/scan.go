// Package repocheck finds content that must not be published in this public
// repository: real IP addresses, home directory paths and, when a contributor
// supplies a private list, banned words such as names or hostnames.
package repocheck

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Rules a Finding can report.
const (
	RuleIPAddress  = "IPv4 address outside loopback and documentation ranges"
	RuleHomePath   = "home directory path"
	RuleBannedWord = "banned word"
)

// Finding is one line that breaks a rule. It never carries the matched text,
// so a report can be shared without repeating what it found.
type Finding struct {
	File string
	Line int
	Rule string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Rule) }

// homePrefixes are split so this file does not trip its own rule.
var homePrefixes = []string{"/" + "home/", "/" + "Users/"}

var ipv4Pattern = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)

// allowedIPv4 is loopback, the documentation ranges of RFC 5737, and the
// unspecified address, which documents a listen-on-all-interfaces setting.
var allowedIPv4 = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("0.0.0.0/32"),
}

// Scan reports every line of content that breaks a rule. name is used only to
// label findings. Each banned word is matched case-insensitively anywhere in
// a line, so it also catches the word inside a longer one. Binary content,
// recognised by a NUL byte, is skipped.
func Scan(name string, content []byte, banned []string) []Finding {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	var findings []Finding
	for i, line := range strings.Split(string(content), "\n") {
		if hasBannedWord(line, banned) {
			findings = append(findings, Finding{File: name, Line: i + 1, Rule: RuleBannedWord})
		}
		if hasPublicIPv4(line) {
			findings = append(findings, Finding{File: name, Line: i + 1, Rule: RuleIPAddress})
		}
		if hasHomePath(line) {
			findings = append(findings, Finding{File: name, Line: i + 1, Rule: RuleHomePath})
		}
	}
	return findings
}

func hasPublicIPv4(line string) bool {
	for _, m := range ipv4Pattern.FindAllString(line, -1) {
		addr, ok := parseIPv4(m)
		if !ok {
			continue // an octet over 255: not an address
		}
		if !inAllowedRange(addr) {
			return true
		}
	}
	return false
}

// parseIPv4 reads four dotted decimal octets, accepting zero padding, which
// netip.ParseAddr rejects: a padded address still names a real host.
func parseIPv4(s string) (netip.Addr, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	var octets [4]byte
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n > 255 {
			return netip.Addr{}, false
		}
		octets[i] = byte(n)
	}
	return netip.AddrFrom4(octets), true
}

func inAllowedRange(addr netip.Addr) bool {
	for _, p := range allowedIPv4 {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func hasHomePath(line string) bool {
	for _, p := range homePrefixes {
		if strings.Contains(line, p) {
			return true
		}
	}
	return false
}

func hasBannedWord(line string, banned []string) bool {
	if len(banned) == 0 {
		return false
	}
	lower := strings.ToLower(line)
	for _, w := range banned {
		if strings.Contains(lower, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

// LoadBannedWords reads a banned-word list: one word per line, with blank
// lines and lines starting with # ignored. The list is meant to live outside
// the repository, so that it does not publish what it protects.
func LoadBannedWords(path string) ([]string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- contributor-supplied path
	if err != nil {
		// Drop the path: it usually sits under a home directory, and the
		// error may be pasted somewhere public.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("read banned words: %w", err)
	}
	var words []string
	for _, line := range strings.Split(string(data), "\n") {
		w := strings.TrimSpace(line)
		if w == "" || strings.HasPrefix(w, "#") {
			continue
		}
		words = append(words, w)
	}
	return words, nil
}
