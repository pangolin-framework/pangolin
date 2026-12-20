package interactionui

import (
	"strings"
	"testing"
)

func TestTenantBrand(t *testing.T) {
	for _, b := range []Brand{{Logo: "//evil"}, {Palette: "red;"}, {Background: "url()"}, {Language: "bad"}} {
		if _, err := b.Normalize(); err == nil {
			t.Fatal("invalid brand")
		}
	}
	p, e := New(nil)
	if e != nil {
		t.Fatal(e)
	}
	for lang, label := range map[string]string{"ja": "パスワード", "zh-Hant": "密碼", "en": "Password"} {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			brand, e := (Brand{Language: lang, Logo: "mark", Background: "mist", Palette: "plum"}).Normalize()
			if e != nil {
				t.Fatal(e)
			}
			data, e := p.Render(t.Context(), View{Step: "login", Product: "<unsafe>", Action: "/local", Brand: brand, ShowPassword: true})
			if e != nil || !strings.Contains(string(data), label) || strings.Contains(string(data), "<unsafe>") || !strings.Contains(string(data), "/oidc-brand/mark.svg") {
				t.Fatal("brand isolation", e)
			}
		})
	}
}
