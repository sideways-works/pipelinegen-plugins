package forge

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxDescription is the most characters GitHub takes in a commit status's description; it
// refuses the whole status when there are more.
const maxDescription = 140

// ellipsis ends a shortened description; it counts as one character.
const ellipsis = "…"

// fitDescription shortens a description to maxDescription characters, counted in characters, not
// bytes. It ends a shortened one with an ellipsis, cuts after a whole word when one ends in the last
// fifth of the room, and never inside a character.
func fitDescription(s string) string {
	if utf8.RuneCountInString(s) <= maxDescription {
		return s
	}

	rs := []rune(s)
	room := maxDescription - utf8.RuneCountInString(ellipsis)

	cut := room
	for i := room; i >= room*4/5; i-- {
		if unicode.IsSpace(rs[i]) {
			cut = i

			break
		}
	}

	kept := strings.TrimRightFunc(string(rs[:cut]), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",;:", r)
	})
	if kept == "" {
		kept = string(rs[:room])
	}

	return kept + ellipsis
}
