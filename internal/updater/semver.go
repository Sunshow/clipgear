package updater

import (
	"strconv"
	"strings"
)

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   []string
}

func NormalizeVersion(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	return strings.TrimSpace(s)
}

func parseSemver(raw string) (parsedSemver, bool) {
	s := NormalizeVersion(raw)
	if s == "" {
		return parsedSemver{}, false
	}
	// Strip +build metadata per SemVer 2.0.0
	if plusIdx := strings.IndexByte(s, '+'); plusIdx >= 0 {
		s = s[:plusIdx]
	}
	var prePart string
	if dashIdx := strings.IndexByte(s, '-'); dashIdx >= 0 {
		prePart = s[dashIdx+1:]
		s = s[:dashIdx]
		if prePart == "" {
			return parsedSemver{}, false
		}
	}

	nums := strings.Split(s, ".")
	if len(nums) < 2 || len(nums) > 3 {
		return parsedSemver{}, false
	}
	vals := [3]int{}
	for i, part := range nums {
		if part == "" {
			return parsedSemver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return parsedSemver{}, false
		}
		vals[i] = n
	}

	var pre []string
	if prePart != "" {
		pre = strings.Split(prePart, ".")
		for _, tok := range pre {
			if tok == "" {
				return parsedSemver{}, false
			}
		}
	}
	return parsedSemver{
		major: vals[0],
		minor: vals[1],
		patch: vals[2],
		pre:   pre,
	}, true
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// CompareSemver compares two semantic version strings (with or without leading "v").
// Returns -1 if a < b, 0 if a == b, +1 if a > b, and ok=false if either is invalid.
func CompareSemver(a, b string) (int, bool) {
	va, okA := parseSemver(a)
	vb, okB := parseSemver(b)
	if !okA || !okB {
		return 0, false
	}
	if c := compareInt(va.major, vb.major); c != 0 {
		return c, true
	}
	if c := compareInt(va.minor, vb.minor); c != 0 {
		return c, true
	}
	if c := compareInt(va.patch, vb.patch); c != 0 {
		return c, true
	}

	// Normal version has higher precedence than a pre-release version: 1.0.0 > 1.0.0-rc.1
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0, true
	}
	if len(va.pre) == 0 {
		return 1, true
	}
	if len(vb.pre) == 0 {
		return -1, true
	}

	limit := len(va.pre)
	if len(vb.pre) < limit {
		limit = len(vb.pre)
	}
	for i := 0; i < limit; i++ {
		ta, tb := va.pre[i], vb.pre[i]
		if ta == tb {
			continue
		}
		na, errA := strconv.Atoi(ta)
		nb, errB := strconv.Atoi(tb)
		if errA == nil && errB == nil {
			return compareInt(na, nb), true
		}
		if errA == nil {
			// Numeric identifiers always have lower precedence than non-numeric identifiers
			return -1, true
		}
		if errB == nil {
			return 1, true
		}
		if ta < tb {
			return -1, true
		}
		return 1, true
	}
	return compareInt(len(va.pre), len(vb.pre)), true
}

func IsNewerVersion(currentVersion, candidateVersion string) bool {
	cmp, ok := CompareSemver(currentVersion, candidateVersion)
	return ok && cmp < 0
}
