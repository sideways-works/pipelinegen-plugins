package forge

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sideways-works/pipelinegen/plugin"
)

// postedDescription is the description the status call sends for text.
func postedDescription(t *testing.T, text string) string {
	t.Helper()

	args, err := json.Marshal(plugin.StatusArgs{Commit: "abc", Context: "ci/unit", State: "success", Text: text})
	if err != nil {
		t.Fatal(err)
	}

	round, err := status(Config{API: DefaultAPI, Remote: "https://github.com/o/r.git"}, plugin.ExchangeRequest{Args: args}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(round.Requests) != 1 {
		t.Fatalf("requests: %+v", round.Requests)
	}

	var body statusBody
	if err := json.Unmarshal([]byte(round.Requests[0].Body), &body); err != nil {
		t.Fatal(err)
	}

	return body.Description
}

func TestAStatusThatFitsIsPostedAsItIs(t *testing.T) {
	for _, text := range []string{
		"2 of 5 slices ran, all passed",
		strings.Repeat("a", maxDescription),
		// over 140 bytes, but 140 characters
		strings.Repeat("ü", maxDescription),
	} {
		if got := postedDescription(t, text); got != text {
			t.Errorf("%d characters posted as %q", utf8.RuneCountInString(text), got)
		}
	}
}

func TestALongStatusIsCutAfterAWord(t *testing.T) {
	text := "train 13: 627 of 905 slices ran, all passed, interface-methods left out 67, method-sets left out 12, " +
		"pure-functions left out 124, pure-initialisers le"

	got := postedDescription(t, text)

	want := "train 13: 627 of 905 slices ran, all passed, interface-methods left out 67, method-sets left out 12, " +
		"pure-functions left out 124…"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestALongMultiByteStatusIsCutBetweenCharacters(t *testing.T) {
	for name, text := range map[string]string{
		"words":                strings.Repeat("Prüfung läuft ", 20),
		"one long word":        strings.Repeat("\u8a66", 200),
		"four-byte characters": strings.Repeat("🚂", 141),
	} {
		got := postedDescription(t, text)

		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxDescription || !strings.HasSuffix(got, ellipsis) ||
			!strings.HasPrefix(text, strings.TrimSuffix(got, ellipsis)) {
			t.Errorf("%s: %d characters, valid %v: %q", name, utf8.RuneCountInString(got), utf8.ValidString(got), got)
		}
	}

	if got := fitDescription(strings.Repeat("Prüfung läuft ", 20)); !strings.HasSuffix(got, "läuft…") && !strings.HasSuffix(got, "Prüfung…") {
		t.Errorf("cut inside a word: %q", got)
	}
}
