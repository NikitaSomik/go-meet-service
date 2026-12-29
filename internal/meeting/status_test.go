package meeting_test

import (
	"errors"
	"testing"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func TestParseStatusTakesTheTwoStatuses(t *testing.T) {
	t.Parallel()

	for written, want := range map[string]meeting.Status{"open": meeting.StatusOpen, "ended": meeting.StatusEnded} {
		if got, err := meeting.ParseStatus(written); got != want || err != nil {
			t.Errorf("%s: got %q and %v, want %q", written, got, err, want)
		}
	}
}

func TestParseStatusRefusesAnythingElse(t *testing.T) {
	t.Parallel()

	for _, written := range []string{"", "OPEN", " open", "live"} {
		if _, err := meeting.ParseStatus(written); !errors.Is(err, meeting.ErrStatusUnknown) {
			t.Errorf("%q: got %v, want meeting.ErrStatusUnknown", written, err)
		}
	}
}
