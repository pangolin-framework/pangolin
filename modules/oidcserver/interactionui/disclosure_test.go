package interactionui

import (
	"strings"
	"testing"
)

func TestDisclosuresAndLogoutMessages(t *testing.T) {
	p, e := New(nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, row := range []struct {
		lang  string
		words []string
	}{
		{"zh-Hant", []string{"缺少 ID Token 提示", "ID Token 提示無效", "登出回呼網址未登記", "姓名", "租戶識別碼"}},
		{"en", []string{"requires an ID token hint", "hint is invalid", "registered URI", "your name", "tenant ID"}},
		{"ja", []string{"ヒントが必要", "ヒントが無効", "登録内容", "氏名", "テナント ID"}},
	} {
		v := View{Step: "error", Action: "/t/a/", Brand: Brand{Language: row.lang}}
		for i, reason := range []LogoutError{MissingLogoutHint, InvalidLogoutHint, InvalidLogoutRedirect} {
			v.LogoutError = reason
			b, err := p.Render(t.Context(), v)
			if err != nil || !strings.Contains(string(b), row.words[i]) || strings.Contains(string(b), "<form") {
				t.Fatal(row.lang, reason, err)
			}
		}
		v.Step = "consent"
		v.IncludeTenantID = true
		v.UserInfoClaims = []string{"name"}
		b, err := p.Render(t.Context(), v)
		if err != nil || !strings.Contains(string(b), row.words[3]) || !strings.Contains(string(b), row.words[4]) {
			t.Fatal(row.lang, err)
		}
	}
}
