package jobs

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/amidaware/tacticalrmm/api/go/internal/pep440"
)

var qdtBuildVersion = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)-qdt([0-9]+)$`)

func agentCompatibilityVersion(raw string) (pep440.Version, error) {
	raw = strings.TrimSpace(raw)
	if parts := qdtBuildVersion.FindStringSubmatch(raw); parts != nil {
		if _, err := canonicalVersion(raw); err != nil {
			return pep440.Version{}, err
		}
		raw = parts[1]
	}
	return pep440.Parse(raw)
}

func canonicalVersion(raw string) (string, error) {
	if parts := qdtBuildVersion.FindStringSubmatch(raw); parts != nil {
		base, err := pep440.Canonical(parts[1])
		if err != nil {
			return "", err
		}
		revision, err := strconv.ParseUint(parts[2], 10, 64)
		if err != nil || revision == 0 {
			return base, err
		}
		// Keep QDT builds distinct from both the base release and PEP 440 local labels.
		return base + "|qdt|" + strconv.FormatUint(revision, 10), nil
	}
	return pep440.Canonical(raw)
}
