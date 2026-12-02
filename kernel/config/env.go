package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ErrDuplicateEnvKey reports that two or more environment variables normalize
// to the same configuration key. Startup must fail closed rather than picking
// an arbitrary winner.
var ErrDuplicateEnvKey = errors.New("CONFIG_ENV_DUPLICATE_KEY")

// ErrInvalidEnvStyle reports an unknown EnvNamingStyle.
var ErrInvalidEnvStyle = errors.New("CONFIG_ENV_INVALID_STYLE")

// EnvNamingStyle controls how environment variable names map to configuration keys.
type EnvNamingStyle string

const (
	// EnvStyleDotNet follows .NET configuration conventions: "__" maps to ":"
	// (or Separator when explicitly set), and key matching / collision checks
	// are ordinal case-insensitive (preserving camelCase when matched against
	// KnownKeys or emitting normalized keys).
	EnvStyleDotNet EnvNamingStyle = "dotnet"

	// EnvStyleDoubleUnderscoreUpper maps UPPER__DOUBLE__UNDERSCORE names by
	// replacing "__" with Separator (default ".") and lowercasing segments,
	// preserving single underscores inside segment names (e.g.
	// UOW__DEFAULT_TIMEOUT -> uow.default_timeout).
	EnvStyleDoubleUnderscoreUpper EnvNamingStyle = "double_underscore_upper"

	// EnvStyleUpperSnake maps UPPER_SNAKE_CASE names (e.g.
	// UOW_DEFAULT_TIMEOUT). When KnownKeys are supplied, each known key's
	// UPPER_SNAKE form is matched unambiguously so underscores inside segment
	// names (like default_timeout) are preserved. Without KnownKeys, "_" is
	// converted to Separator (default ".") and lowercased.
	EnvStyleUpperSnake EnvNamingStyle = "upper_snake"
)

// EnvOptions configures EnvSource normalization and strict collision detection.
type EnvOptions struct {
	// Prefix filters environment variables to those starting with Prefix and
	// strips Prefix before key normalization. Empty accepts all variables.
	Prefix string
	// Style selects the naming convention. Defaults to EnvStyleDoubleUnderscoreUpper.
	Style EnvNamingStyle
	// Separator overrides the hierarchical key separator. Defaults to ":" for
	// EnvStyleDotNet and "." for other styles.
	Separator string
	// KnownKeys optionally lists canonical configuration keys (for example from
	// StartupRules) so normalized environment variables resolve to exact
	// canonical keys and reject ambiguous collisions.
	KnownKeys []string
}

// EnvSourceFromOS reads os.Environ() with opts into an "environment" Source.
func EnvSourceFromOS(opts EnvOptions) (Source, error) {
	return EnvSource(os.Environ(), opts)
}

// EnvSource parses KEY=VALUE entries using opts into a Source named
// "environment". Any two entries that normalize to the same configuration key
// (checked case-insensitively using ordinalKey) fail closed with
// ErrDuplicateEnvKey. Errors never include configuration values.
func EnvSource(environ []string, opts EnvOptions) (Source, error) {
	style := opts.Style
	if style == "" {
		style = EnvStyleDoubleUnderscoreUpper
	}
	sep := opts.Separator
	switch style {
	case EnvStyleDotNet:
		if sep == "" {
			sep = ":"
		}
	case EnvStyleDoubleUnderscoreUpper, EnvStyleUpperSnake:
		if sep == "" {
			sep = "."
		}
	default:
		return Source{}, fmt.Errorf("%w: %q", ErrInvalidEnvStyle, style)
	}

	knownLookup, err := buildKnownLookup(opts.KnownKeys, style, sep)
	if err != nil {
		return Source{}, err
	}

	values := map[string]string{}
	seenOrdinal := map[string]string{} // ordinal(canonicalKey) -> first raw env var name

	// Sort a copy of environ only for deterministic error reporting when
	// collisions occur; never rely on map order.
	entries := append([]string(nil), environ...)
	sort.Strings(entries)

	for _, entry := range entries {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		rawName := entry[:eq]
		val := entry[eq+1:]

		trimmed, ok := stripEnvPrefix(rawName, opts.Prefix, style == EnvStyleDotNet)
		if !ok || trimmed == "" {
			continue
		}

		canonical, ok := normalizeEnvKey(trimmed, style, sep, knownLookup)
		if !ok || strings.TrimSpace(canonical) == "" {
			continue
		}

		ord := ordinalKey(canonical)
		if prevRaw, dup := seenOrdinal[ord]; dup {
			return Source{}, fmt.Errorf("%w: environment variables %q and %q collide on key %q", ErrDuplicateEnvKey, prevRaw, rawName, canonical)
		}
		seenOrdinal[ord] = rawName
		values[canonical] = val
	}

	return Source{Name: "environment", Values: values}, nil
}

// KnownKeysFromRules extracts rule keys for EnvOptions.KnownKeys.
func KnownKeysFromRules(rules []Rule) []string {
	keys := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.Key != "" {
			keys = append(keys, r.Key)
		}
	}
	return keys
}

func buildKnownLookup(knownKeys []string, style EnvNamingStyle, sep string) (map[string]string, error) {
	if len(knownKeys) == 0 {
		return nil, nil
	}
	lookup := make(map[string]string, len(knownKeys))
	for _, k := range knownKeys {
		norm := knownKeySignature(k, style, sep)
		if prev, exists := lookup[norm]; exists && prev != k {
			return nil, fmt.Errorf("%w: known keys %q and %q collide under style %s", ErrDuplicateEnvKey, prev, k, style)
		}
		lookup[norm] = k
	}
	return lookup, nil
}

func knownKeySignature(key string, style EnvNamingStyle, sep string) string {
	switch style {
	case EnvStyleUpperSnake:
		s := strings.ReplaceAll(key, ".", "_")
		s = strings.ReplaceAll(s, ":", "_")
		if sep != "" && sep != "." && sep != ":" {
			s = strings.ReplaceAll(s, sep, "_")
		}
		return ordinalKey(s)
	case EnvStyleDoubleUnderscoreUpper:
		s := strings.ReplaceAll(key, ".", sep)
		s = strings.ReplaceAll(s, ":", sep)
		return ordinalKey(s)
	case EnvStyleDotNet:
		s := strings.ReplaceAll(key, ".", sep)
		s = strings.ReplaceAll(s, ":", sep)
		return ordinalKey(s)
	default:
		return ordinalKey(key)
	}
}

func stripEnvPrefix(name, prefix string, caseInsensitive bool) (string, bool) {
	if prefix == "" {
		return name, true
	}
	if len(name) < len(prefix) {
		return "", false
	}
	head := name[:len(prefix)]
	if caseInsensitive {
		if ordinalKey(head) != ordinalKey(prefix) {
			return "", false
		}
		return name[len(prefix):], true
	}
	if head != prefix {
		return "", false
	}
	return name[len(prefix):], true
}

func normalizeEnvKey(trimmed string, style EnvNamingStyle, sep string, known map[string]string) (string, bool) {
	switch style {
	case EnvStyleDotNet:
		replaced := strings.ReplaceAll(trimmed, "__", sep)
		if known != nil {
			if canonical, ok := known[ordinalKey(replaced)]; ok {
				return canonical, true
			}
		}
		return replaced, true

	case EnvStyleDoubleUnderscoreUpper:
		if trimmed != strings.ToUpper(trimmed) {
			// Accept mixed-case only after lowering, still collision-checked.
		}
		replaced := strings.ToLower(strings.ReplaceAll(trimmed, "__", sep))
		if known != nil {
			if canonical, ok := known[ordinalKey(replaced)]; ok {
				return canonical, true
			}
		}
		return replaced, true

	case EnvStyleUpperSnake:
		if known != nil {
			if canonical, ok := known[ordinalKey(trimmed)]; ok {
				return canonical, true
			}
		}
		return strings.ToLower(strings.ReplaceAll(trimmed, "_", sep)), true

	default:
		return "", false
	}
}
