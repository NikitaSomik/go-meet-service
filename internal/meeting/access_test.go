package meeting_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestAnAccessTokenPrintedOrLoggedNamesItsUserAndNotItself(t *testing.T) {
	t.Parallel()
	token := tokenOf(host)

	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("a token logged by mistake", "token", token)

	for how, written := range map[string]string{
		"printed with %v":          fmt.Sprintf("%v", token),
		"printed with %+v":         fmt.Sprintf("%+v", token),
		"logged by a JSON handler": logged.String(),
	} {
		if strings.Contains(written, token.Raw) {
			t.Errorf("%s: %q holds the token", how, written)
		}
		if !strings.Contains(written, "user 7") {
			t.Errorf("%s: %q does not name user 7", how, written)
		}
	}
}
