package meeting_test

import (
	"errors"
	"testing"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func TestParseLanguageTakesTheThreeLanguagesByTheirCodes(t *testing.T) {
	t.Parallel()

	for code, want := range map[string]meeting.Language{
		"en": meeting.LanguageEnglish,
		"de": meeting.LanguageGerman,
		"uk": meeting.LanguageUkrainian,
	} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()

			got, err := meeting.ParseLanguage(code)

			if err != nil || got != want {
				t.Errorf("got %q, %v; want %q", got, err, want)
			}
		})
	}
}

func TestParseLanguageRefusesAnyOtherCode(t *testing.T) {
	t.Parallel()

	for name, code := range map[string]string{
		"a language Transcript does not take": "fr",
		"in capitals":                         "EN",
		"with a region":                       "en-US",
		"with spaces around":                  " uk ",
		"empty":                               "",
		"a name, not a code":                  "Deutsch",
		"with a diacritic":                    "ük",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := meeting.ParseLanguage(code)

			if !errors.Is(err, meeting.ErrLanguageUnknown) {
				t.Errorf("got %v, want ErrLanguageUnknown", err)
			}
		})
	}
}

func TestARecordingChoiceTakesALanguageOnlyForARecordedMeeting(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		choice meeting.RecordingChoice
		want   error
	}{
		"not recorded, no language":    {choice: meeting.RecordingChoice{Recorded: false, Language: meeting.NoLanguage}},
		"recorded, no language":        {choice: meeting.RecordingChoice{Recorded: true, Language: meeting.NoLanguage}},
		"recorded in English":          {choice: meeting.RecordingChoice{Recorded: true, Language: meeting.LanguageEnglish}},
		"not recorded, but in English": {choice: meeting.RecordingChoice{Recorded: false, Language: meeting.LanguageEnglish}, want: meeting.ErrLanguageWithoutRecording},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if err := c.choice.Check(); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}
