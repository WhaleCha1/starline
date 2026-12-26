// Package semver defines the release version policy shared by IPC and updates.
package semver

import (
	"errors"
	"strconv"
	"strings"

	modsemver "golang.org/x/mod/semver"
)

// ErrInvalidVersion identifies a malformed or out-of-range release version.
var ErrInvalidVersion = errors.New("invalid version string")

// Validate accepts complete release versions, with an optional v or V prefix.
func Validate(raw string) error {
	_, err := normalize(raw)
	return err
}

// Compare checks both operands before ordering them. x/mod otherwise orders
// invalid versions below valid ones, which is unsafe for a minimum version.
func Compare(a, b string) (int, error) {
	x, err := normalize(a)
	if err != nil {
		return 0, err
	}
	y, err := normalize(b)
	if err != nil {
		return 0, err
	}
	return modsemver.Compare(x, y), nil
}

func normalize(raw string) (string, error) {
	s := strings.Trim(raw, " ")
	if len(s) == 0 || len(s) > 64 {
		return "", ErrInvalidVersion
	}
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}

	// Preserve the updater's three uint64 components. x/mod also accepts
	// abbreviated versions and arbitrarily large core numbers.
	base, build, hasBuild := strings.Cut(s, "+")
	core, pre, hasPre := strings.Cut(base, "-")
	if strings.Count(core, ".") != 2 {
		return "", ErrInvalidVersion
	}
	for part := range strings.SplitSeq(core, ".") {
		if _, err := strconv.ParseUint(part, 10, 64); err != nil {
			return "", ErrInvalidVersion
		}
	}

	v := "v" + s
	if modsemver.IsValid(v) {
		return v, nil
	}
	if !hasPre {
		return "", ErrInvalidVersion
	}

	// Legacy numeric prereleases such as 1.0.0-001 compare equal to 1.0.0-1.
	// Normalize only for precedence, never rewrite the signed version string.
	ids := strings.Split(pre, ".")
	for i, id := range ids {
		if len(id) > 1 && id[0] == '0' && strings.TrimLeft(id, "0123456789") == "" {
			ids[i] = strings.TrimLeft(id, "0")
			if ids[i] == "" {
				ids[i] = "0"
			}
		}
	}
	v = "v" + core + "-" + strings.Join(ids, ".")
	if hasBuild {
		v += "+" + build
	}
	if !modsemver.IsValid(v) {
		return "", ErrInvalidVersion
	}
	return v, nil
}
