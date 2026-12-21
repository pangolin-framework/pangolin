package interactionui

import (
	"errors"
	"regexp"
)

// Brand contains trusted identifiers, never a URL or raw CSS.
type Brand struct {
	Language   string `json:"language"`
	Palette    string `json:"palette"`
	Background string `json:"background"`
	Logo       string `json:"logo,omitempty"`
}

var assetID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")

// Normalize validates transport identifiers. Each renderer owns its defaults.
func (b Brand) Normalize() (Brand, error) {
	for _, id := range []string{b.Language, b.Palette, b.Background, b.Logo} {
		if id != "" && !assetID.MatchString(id) {
			return Brand{}, errors.New("invalid login brand")
		}
	}
	return b, nil
}
