package meeting_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func TestParseNameTakesANameWithoutTheSpacesAroundIt(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		sent string
		want meeting.Name
	}{
		"a name":                          {"Weekly sync", "Weekly sync"},
		"spaces around":                   {"  Weekly sync\n", "Weekly sync"},
		"spaces around, no-break":         {"\u00a0Weekly sync\u00a0", "Weekly sync"},
		"with diacritics":                 {"Gespräch mit Zoë", "Gespräch mit Zoë"},
		"one character":                   {"Q", "Q"},
		"only an emoji":                   {"🎉", "🎉"},
		"only punctuation":                {"...", "..."},
		"200 characters, two bytes each":  {strings.Repeat("ü", 200), meeting.Name(strings.Repeat("ü", 200))},
		"200 characters and spaces about": {" " + strings.Repeat("a", 200) + " ", meeting.Name(strings.Repeat("a", 200))},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := meeting.ParseName(c.sent)

			if err != nil || got != c.want {
				t.Errorf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestParseNameRefusesWhatIsNoName(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		sent string
		want error
	}{
		"empty":                       {"", meeting.ErrNameBlank},
		"only spaces":                 {" \t\u00a0", meeting.ErrNameBlank},
		"only what shows nothing":     {"\u200b\u2060\u00ad", meeting.ErrNameBlank},
		"a filler that is a letter":   {"\u3164", meeting.ErrNameBlank},
		"201 characters":              {strings.Repeat("ü", 201), meeting.ErrNameTooLong},
		"a line break":                {"Weekly\nsync", meeting.ErrNameWithControlCharacters},
		"a line separator":            {"Weekly\u2028sync", meeting.ErrNameWithControlCharacters},
		"a paragraph separator":       {"Weekly\u2029sync", meeting.ErrNameWithControlCharacters},
		"a NUL, which no table keeps": {"Weekly\x00sync", meeting.ErrNameWithControlCharacters},
		"a change of text direction":  {"Weekly \u202esync", meeting.ErrNameWithControlCharacters},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := meeting.ParseName(c.sent)

			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}
