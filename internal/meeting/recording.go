package meeting

import (
	"errors"
	"slices"
)

var (
	// ErrLanguageUnknown refuses a language Transcript does not transcribe.
	ErrLanguageUnknown = errors.New("the language is not one a recording may be in")
	// ErrLanguageWithoutRecording refuses a language for a meeting that is not recorded.
	ErrLanguageWithoutRecording = errors.New("a language is chosen only for a recorded meeting")
)

// Language is the language a recorded meeting is spoken in, as its creator said.
type Language string

const (
	// NoLanguage is a recorded meeting whose creator did not say its language, and every
	// meeting not recorded: Transcript then detects it.
	NoLanguage        Language = ""
	LanguageEnglish   Language = "en"
	LanguageGerman    Language = "de"
	LanguageUkrainian Language = "uk"
)

// ParseLanguage takes one of the languages a recording may be in, written exactly as its
// code; anything else is ErrLanguageUnknown.
func ParseLanguage(code string) (Language, error) {
	language := Language(code)
	if !slices.Contains([]Language{LanguageEnglish, LanguageGerman, LanguageUkrainian}, language) {
		return NoLanguage, ErrLanguageUnknown
	}
	return language, nil
}

// RecordingChoice is what the creator chose when starting a meeting: whether it is
// recorded and in which language. It is fixed for the meeting's life.
type RecordingChoice struct {
	Recorded bool
	Language Language
}

// Check refuses a language chosen for a meeting that is not recorded.
func (c RecordingChoice) Check() error {
	if !c.Recorded && c.Language != NoLanguage {
		return ErrLanguageWithoutRecording
	}
	return nil
}

// RecordingState is where the recording of a meeting stands, so that a page knows whether
// to wait for a transcript.
type RecordingState string

const (
	// NoRecording is a meeting whose creator did not choose to record it.
	NoRecording RecordingState = ""
	// RecordingUnderway lasts from the start of the meeting until Transcript takes the
	// recording, unless the meeting ends without one.
	RecordingUnderway   RecordingState = "recording"
	RecordingHandedOver RecordingState = "handed_over"
	// RecordingEmpty is a recorded meeting that ended with no audio track published:
	// Transcript is given nothing.
	RecordingEmpty RecordingState = "empty"
)

func (m Meeting) RecordingState() RecordingState {
	if !m.Recording.Recorded {
		return NoRecording
	}
	if !m.HandedOverAt.IsZero() {
		return RecordingHandedOver
	}
	if m.Status == StatusEnded && !m.HasTracks {
		return RecordingEmpty
	}
	return RecordingUnderway
}
