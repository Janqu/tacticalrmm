// Package cmdsafety is the hard, code-level block on catastrophic commands for
// the AI chat's tool calls (port of qdt_mcp/safety.py). The system prompt only
// asks the model to confirm first; this gate holds even after confirmation or
// a prompt injection. It is deliberately a small curated list (whole-disk
// wipes, root-level mass deletion, ransomware precursors), not a general
// "destructive command" detector.
package cmdsafety

import (
	"errors"
	"regexp"
)

// ErrDangerous carries Django's DangerousCommandError message verbatim.
var ErrDangerous = errors.New("This command matches a blocked pattern (whole-disk wipe, " +
	"root-level mass deletion, or a ransomware precursor such as " +
	"deleting shadow copies/backups) and cannot be run or saved " +
	"through the AI chat, confirmed or not. Do this by hand if it " +
	"is really intended.")

// Patterns are copied verbatim from qdt_mcp/safety.py; Python's re.IGNORECASE
// becomes (?i). RE2 and Python agree on \b, \s and $ (no MULTILINE) here.
var patterns = func() []*regexp.Regexp {
	raw := []string{
		// whole-disk / filesystem wipe
		`\bformat\s+[a-z]:`,
		`\bmkfs(\.\w+)?\b`,
		`\bdiskpart\b`,
		`\bclear-disk\b`,
		`\bremove-partition\b`,
		`\bdd\s+.*\bif=/dev/(zero|random|urandom)\b.*\bof=/dev/`,
		`\bwipefs\b`,
		`\bsdelete\b`,
		`\bshred\b.*/dev/`,
		// mass deletion at a filesystem root
		`\brm\s+(-[a-z]*\s+)*-[a-z]*r[a-z]*f?[a-z]*\s+(--no-preserve-root\s+)?(/|/\*|~|~/\*)(\s|$)`,
		`\bremove-item\b.*-recurse\b.*-force\b.*[a-z]:\\\s*(\*)?\s*($|-)`,
		`\bdel\s+(/[a-z]\s+)*[a-z]:\\\\?\*`,
		`\brmdir\s+/s\s+/q\s+[a-z]:\\`,
		// ransomware precursors: kill backups/recovery before encrypting
		`\bvssadmin\b.*\bdelete\b.*\bshadows\b`,
		`\bwbadmin\b.*\bdelete\b.*\b(catalog|backup)\b`,
		`\bbcdedit\b.*\brecoveryenabled\b.*\bno\b`,
		`\bcipher\b\s+/w\b`,
	}
	out := make([]*regexp.Regexp, len(raw))
	for i, p := range raw {
		out[i] = regexp.MustCompile("(?i)" + p)
	}
	return out
}()

// Check returns ErrDangerous if text matches a known catastrophic pattern.
func Check(text string) error {
	for _, p := range patterns {
		if p.MatchString(text) {
			return ErrDangerous
		}
	}
	return nil
}
