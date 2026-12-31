package oskeyring

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

type cmdRunner interface {
	run(ctx context.Context, stdin string, name string, args ...string) (stdout, stderr string, exitCode int, err error)
}

type osCmdRunner struct{}

func (osCmdRunner) run(ctx context.Context, stdin string, name string, args ...string) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	stdout := outBuf.String()
	stderr := errBuf.String()
	clear(outBuf.Bytes())
	clear(errBuf.Bytes())
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout, stderr, exitErr.ExitCode(), nil
		}
		return stdout, stderr, -1, err
	}
	return stdout, stderr, 0, nil
}

func escapeWinSegment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '%', ':', '*', '?', '/':
			b.WriteByte('%')
			const digits = "0123456789ABCDEF"
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&0x0f])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unescapeWinSegment(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			if i+2 >= len(s) {
				return "", false
			}
			hi, ok1 := fromHex(s[i+1])
			lo, ok2 := fromHex(s[i+2])
			if !ok1 || !ok2 {
				return "", false
			}
			b.WriteByte((hi << 4) | lo)
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	default:
		return 0, false
	}
}

func winTargetPrefix(service string) string {
	return "pangolin:" + escapeWinSegment(service) + ":"
}

func winTargetName(service, account string) string {
	return winTargetPrefix(service) + escapeWinSegment(account)
}

func parseWinTargetAccount(service, targetName string) (string, bool) {
	prefix := winTargetPrefix(service)
	if !strings.HasPrefix(targetName, prefix) {
		return "", false
	}
	return unescapeWinSegment(strings.TrimPrefix(targetName, prefix))
}

func escapeDarwinQuoted(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}

// formatDarwinAddInteractive builds a `security -i` stdin command passing the
// secret as hex (-X) so the secret never appears in argv or process listings.
func formatDarwinAddInteractive(service, account, value string) string {
	svc := escapeDarwinQuoted(service)
	acct := escapeDarwinQuoted(account)
	if value == "" {
		return fmt.Sprintf("add-generic-password -U -s %s -a %s -w \"\"\n", svc, acct)
	}
	return fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", svc, acct, hex.EncodeToString([]byte(value)))
}

// parseDarwinDumpKeychain extracts sorted, deduplicated account names for
// class "genp" entries whose "svce" attribute equals service.
func parseDarwinDumpKeychain(output, service string) []string {
	seen := make(map[string]struct{})
	var (
		inGenp bool
		svce   string
		hasSvc bool
		acct   string
		hasAcc bool
	)
	flush := func() {
		if inGenp && hasSvc && hasAcc && svce == service && acct != "" {
			seen[acct] = struct{}{}
		}
		inGenp = false
		svce = ""
		hasSvc = false
		acct = ""
		hasAcc = false
	}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "keychain:") {
			flush()
			continue
		}
		if strings.HasPrefix(line, "class:") {
			flush()
			inGenp = strings.Contains(line, `"genp"`)
			continue
		}
		if !inGenp {
			continue
		}
		if val, ok := parseDarwinBlobAttr(line, "svce"); ok {
			svce = val
			hasSvc = true
		} else if val, ok := parseDarwinBlobAttr(line, "acct"); ok {
			acct = val
			hasAcc = true
		}
	}
	flush()

	out := make([]string, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func parseDarwinBlobAttr(line, attr string) (string, bool) {
	prefix := `"` + attr + `"<blob>=`
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	raw := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if strings.HasPrefix(raw, "0x") {
		hexPart := raw[2:]
		if idx := strings.IndexAny(hexPart, " \t"); idx >= 0 {
			hexPart = hexPart[:idx]
		}
		b, err := hex.DecodeString(hexPart)
		if err != nil {
			return "", false
		}
		return string(b), true
	}
	if strings.HasPrefix(raw, `"`) {
		s, err := strconv.Unquote(raw)
		if err == nil {
			return s, true
		}
		if strings.HasSuffix(raw, `"`) && len(raw) >= 2 {
			return raw[1 : len(raw)-1], true
		}
	}
	return "", false
}

// parseSecretToolSearchAccounts extracts sorted, deduplicated account names
// from `secret-tool search --all service <service>` output while discarding
// any `secret = ...` lines.
func parseSecretToolSearchAccounts(output, service string) []string {
	seen := make(map[string]struct{})
	var (
		hasSvc  bool
		svcVal  string
		hasAcct bool
		acctVal string
	)
	flush := func() {
		if hasAcct && acctVal != "" && (!hasSvc || svcVal == service) {
			seen[acctVal] = struct{}{}
		}
		hasSvc = false
		svcVal = ""
		hasAcct = false
		acctVal = ""
	}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			continue
		}
		// Explicitly skip secret lines without retaining or parsing their value.
		if strings.HasPrefix(line, "secret =") || strings.HasPrefix(line, "secret=") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "attribute.service = "); ok {
			svcVal = v
			hasSvc = true
		} else if v, ok := strings.CutPrefix(line, "attribute.account = "); ok {
			acctVal = v
			hasAcct = true
		}
	}
	flush()

	out := make([]string, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func classifySecretToolErr(exitCode int, stderr string, execErr error) error {
	if execErr != nil {
		if errors.Is(execErr, context.Canceled) || errors.Is(execErr, context.DeadlineExceeded) {
			return execErr
		}
		if errors.Is(execErr, exec.ErrNotFound) {
			return fmt.Errorf("%w: secret-tool not found (install libsecret-tools or use config.UserSecretsStore)", ErrUnavailable)
		}
		return fmt.Errorf("%w: secret-tool execution failed: %w", ErrUnavailable, execErr)
	}
	lower := strings.ToLower(stderr)
	if exitCode == 1 && (strings.TrimSpace(stderr) == "" || strings.Contains(lower, "no matching")) {
		return config.ErrSecretNotFound
	}
	if strings.Contains(lower, "dbus") || strings.Contains(lower, "d-bus") || strings.Contains(lower, "cannot autolaunch") || strings.Contains(lower, "secret service") {
		return fmt.Errorf("%w: D-Bus Secret Service unavailable (use config.UserSecretsStore on headless hosts)", ErrUnavailable)
	}
	return fmt.Errorf("%w: secret-tool exited with code %d", ErrUnavailable, exitCode)
}

func stripSingleTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return strings.TrimSuffix(s, "\r\n")
	}
	return strings.TrimSuffix(s, "\n")
}
