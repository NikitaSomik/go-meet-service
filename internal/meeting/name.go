package meeting

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrNameBlank refuses a name with nothing to read in it.
	ErrNameBlank = errors.New("the name of the meeting is blank")
	// ErrNameTooLong refuses a name of more than NameAtMost characters.
	ErrNameTooLong = errors.New("the name of the meeting is too long")
	// ErrNameWithControlCharacters refuses a name that would break its line or turn the
	// direction of the text around it.
	ErrNameWithControlCharacters = errors.New("the name of the meeting has control characters")
)

// Name is what the creator called a meeting when starting it.
type Name string

const (
	// NoName is a meeting whose creator gave it none.
	NoName Name = ""
	// NameAtMost is how many characters a name may have.
	NameAtMost = 200
)

// ParseName takes a name as sent, without the spaces around it.
func ParseName(sent string) (Name, error) {
	name := strings.TrimSpace(sent)
	if !strings.ContainsFunc(name, shows) {
		return NoName, ErrNameBlank
	}
	if utf8.RuneCountInString(name) > NameAtMost {
		return NoName, ErrNameTooLong
	}
	if strings.ContainsFunc(name, breaksOrTurnsTheLine) {
		return NoName, ErrNameWithControlCharacters
	}
	return Name(name), nil
}

// shows tells a character a reader sees from a space, a joiner or a filler.
func shows(character rune) bool {
	return unicode.In(character, unicode.L, unicode.N, unicode.P, unicode.S) &&
		!unicode.Is(unicode.Other_Default_Ignorable_Code_Point, character)
}

func breaksOrTurnsTheLine(character rune) bool {
	return unicode.In(character, unicode.Cc, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
}
