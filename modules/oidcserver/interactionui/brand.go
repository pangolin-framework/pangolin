package interactionui

import (
	"errors"
	"regexp"
	"slices"
)

// Brand contains trusted identifiers, never a URL or raw CSS. Hosts supply
// selected logo files at /oidc-brand/{Logo}.svg on their own origin.
type Brand struct {
	Language   string `json:"language"`
	Palette    string `json:"palette"`
	Background string `json:"background"`
	Logo       string `json:"logo,omitempty"`
}

var assetID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")

func (b Brand) Normalize() (Brand, error) {
	if b.Language == "" {
		b.Language = "zh-Hant"
	}
	if b.Palette == "" {
		b.Palette = "forest"
	}
	if b.Background == "" {
		b.Background = "plain"
	}
	if !slices.Contains([]string{"zh-Hant", "en", "ja"}, b.Language) || !slices.Contains([]string{"forest", "ocean", "plum"}, b.Palette) || !slices.Contains([]string{"plain", "mist"}, b.Background) || b.Logo != "" && !assetID.MatchString(b.Logo) {
		return Brand{}, errors.New("invalid login brand")
	}
	return b, nil
}

// Text chooses a translation only from trusted template literals.
func (v View) Text(zh, en, ja string) string {
	switch v.Brand.Language {
	case "en":
		return en
	case "ja":
		return ja
	}
	return zh
}
