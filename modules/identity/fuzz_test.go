package identity_test

import (
	"strings"
	"testing"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
)

func FuzzVerifyPasswordAndTOTP(f *testing.F) {
	fast := modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1, MinLength: 8}
	validHash, err := modid.HashPassword("ValidPass#123", fast)
	if err != nil {
		f.Fatal(err)
	}
	enr, err := modid.GenerateTOTPSecret("panGOlin", "fuzz@example.com")
	if err != nil {
		f.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	validCode, validStep, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		f.Fatal(err)
	}

	f.Add("ValidPass#123", validHash, enr.Secret, validCode, validStep-1)
	f.Add("wrong", "$argon2id$v=19$m=1024,t=1,p=257$c2FsdA$a2V5", enr.Secret, validCode, validStep)
	f.Add("", "", "", "", int64(0))
	f.Add("pass", "$argon2id$v=19$m=99999999,t=1,p=1$c2FsdA$a2V5", "INVALID!!!", "000000", int64(-1))
	f.Add(strings.Repeat("a", 1025), "", "", "", int64(0))

	f.Fuzz(func(t *testing.T, password, encoded, secret, code string, lastUsedStep int64) {
		// Cap memory/iterations in fuzzed PHC strings naturally via VerifyPassword;
		// guard overly expensive legitimate fuzzed m values (> 16384 KiB) to keep fuzz fast.
		if len(encoded) < 256 {
			ok, err := modid.VerifyPassword(password, encoded)
			if len(password) > 1024 && (ok || err == nil) {
				t.Fatalf("oversized password accepted: len=%d ok=%v err=%v", len(password), ok, err)
			}
		}
		ok, step := modid.VerifyTOTPCode(secret, code, now, lastUsedStep)
		if ok && step <= lastUsedStep {
			t.Fatalf("TOTP replay invariant violated: step=%d <= lastUsedStep=%d", step, lastUsedStep)
		}
	})
}
