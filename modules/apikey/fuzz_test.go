package apikey_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/apikey"
)

func FuzzValidatePrefixAndSettingsParsing(f *testing.F) {
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		f.Fatal(err)
	}
	prefixDef := defs[0]
	lenDef := defs[1]
	convs := apikey.SettingConverters()

	f.Add("pgak_", 32, `"pgak_"`, `32`, "pgak_", "32")
	f.Add("sk_live_", 48, `"sk_live_"`, `48`, "sk-live-", "64")
	f.Add("", 0, `null`, `null`, "", "0")
	f.Add("_bad", 29, `"_bad"`, `29`, "bad\r\n", "32.5")
	f.Add("acme\x00", 129, `"ok" "trailing"`, `32 64`, "аcme_", "9999999999999999999999")
	f.Add("a"+strings.Repeat("b", 31), 128, `123`, `"32"`, "a"+strings.Repeat("b", 32), "128")

	f.Fuzz(func(t *testing.T, prefix string, secretLen int, rawPrefixJSON, rawLenJSON, cfgPrefix, cfgLen string) {
		if err := apikey.ValidatePrefix(prefix); err == nil {
			if len(prefix) < apikey.MinPrefixLength || len(prefix) > apikey.MaxPrefixLength {
				t.Fatalf("accepted out-of-range prefix len %d: %q", len(prefix), prefix)
			}
			if len(prefix)+apikey.DisplayHintLength > 64 {
				t.Fatalf("prefix %q + hint exceeds MySQL VARCHAR(64)", prefix)
			}
			for i := 0; i < len(prefix); i++ {
				if prefix[i] > 127 {
					t.Fatalf("accepted non-ASCII prefix: %q", prefix)
				}
			}
		}

		if err := apikey.ValidateSecretLength(secretLen); err == nil {
			if secretLen < apikey.MinSecretLength || secretLen > apikey.MaxSecretLength {
				t.Fatalf("accepted out-of-range secret length: %d", secretLen)
			}
		}

		if err := prefixDef.Validate(json.RawMessage(rawPrefixJSON)); err == nil {
			var decoded string
			if err := json.Unmarshal([]byte(rawPrefixJSON), &decoded); err != nil {
				t.Fatalf("prefixDef.Validate accepted non-JSON-string %q: %v", rawPrefixJSON, err)
			}
			if err := apikey.ValidatePrefix(decoded); err != nil {
				t.Fatalf("prefixDef.Validate accepted invalid prefix %q: %v", decoded, err)
			}
		}

		if err := lenDef.Validate(json.RawMessage(rawLenJSON)); err == nil {
			var decoded int
			if err := json.Unmarshal([]byte(rawLenJSON), &decoded); err != nil {
				t.Fatalf("lenDef.Validate accepted non-int %q: %v", rawLenJSON, err)
			}
			if err := apikey.ValidateSecretLength(decoded); err != nil {
				t.Fatalf("lenDef.Validate accepted invalid length %d from %q: %v", decoded, rawLenJSON, err)
			}
		}

		if raw, err := convs[apikey.SettingKeyPrefix](cfgPrefix); err == nil {
			if err := prefixDef.Validate(raw); err != nil {
				t.Fatalf("prefix converter output %s failed Validate: %v", raw, err)
			}
		}
		if raw, err := convs[apikey.SettingKeySecretLength](cfgLen); err == nil {
			if err := lenDef.Validate(raw); err != nil {
				t.Fatalf("length converter output %s failed Validate: %v", raw, err)
			}
		}
	})
}
