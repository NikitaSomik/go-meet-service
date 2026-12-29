package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

var errQueryNotDecoded = errors.New("the query cannot be decoded")

const (
	workspaceParameter  = "filter[workspace_id]"
	statusParameter     = "filter[status]"
	pageNumberParameter = "page[number]"
	pageSizeParameter   = "page[size]"

	// The bounds are the monolith's.
	pageNumberAtMost = 10_000
	pageSizeAtMost   = 100
	pageSizeUnasked  = 20

	unknownStatus = `The value you selected is not a valid choice. Use "open" or "ended".`
	notAnInteger  = "This value should be of type int."
)

func (m *meetings) list(w http.ResponseWriter, r *http.Request, token meeting.AccessToken) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		refuse(w, r, m.logger, fmt.Errorf("%w: %w", errQueryNotDecoded, err))
		return
	}
	asked, err := listAskedIn(query)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	page, err := m.reader.List(r.Context(), token, asked.workspaceID, asked.status, asked.page)
	if err != nil {
		refuse(w, r, m.logger, err)
		return
	}
	writeDocument(w, r, m.logger, http.StatusOK, listDocumentOf(page, asked))
}

// listAsked is what a request to list meetings asks for.
type listAsked struct {
	workspaceID uuid.UUID
	status      meeting.Status
	page        meeting.Page
}

// listAskedIn reads the parameters Meet knows and ignores the others, as the monolith does;
// every wrong one is refused.
func listAskedIn(query url.Values) (listAsked, error) {
	asked := listAsked{status: meeting.AnyStatus}
	var refused []valueRefused

	if sent := query.Get(workspaceParameter); sent == "" {
		refused = append(refused, valueRefused{source: errorSource{Parameter: workspaceParameter}, detail: blank})
	} else if parsed, isOne := canonicalUUID(sent); isOne {
		asked.workspaceID = parsed
	} else {
		refused = append(refused, valueRefused{source: errorSource{Parameter: workspaceParameter}, detail: notAUUID})
	}
	if query.Has(statusParameter) {
		status, err := meeting.ParseStatus(query.Get(statusParameter))
		if err != nil {
			refused = append(refused, valueRefused{source: errorSource{Parameter: statusParameter}, detail: unknownStatus})
		}
		asked.status = status
	}

	number, whyNoNumber := numberIn(query, pageNumberParameter, 1, pageNumberAtMost)
	if whyNoNumber != "" {
		refused = append(refused, valueRefused{source: errorSource{Parameter: pageNumberParameter}, detail: whyNoNumber})
	}
	size, whyNoSize := numberIn(query, pageSizeParameter, pageSizeUnasked, pageSizeAtMost)
	if whyNoSize != "" {
		refused = append(refused, valueRefused{source: errorSource{Parameter: pageSizeParameter}, detail: whyNoSize})
	}
	asked.page = meeting.Page{Number: number, Size: size}

	if len(refused) > 0 {
		return listAsked{}, &invalidValuesError{refused: refused}
	}
	return asked, nil
}

// numberIn reads a parameter that is a number from 1 to atMost, or says why it is refused.
func numberIn(query url.Values, parameter string, unasked, atMost int) (number int, whyRefused string) {
	if !query.Has(parameter) {
		return unasked, ""
	}
	number, err := strconv.Atoi(query.Get(parameter))
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, notAnInteger
	}
	if number < 1 || number > atMost {
		return 0, fmt.Sprintf("This value should be between 1 and %d.", atMost)
	}
	return number, ""
}

type listDocument struct {
	JSONAPI jsonAPIObject     `json:"jsonapi"`
	Links   pageLinks         `json:"links"`
	Data    []meetingResource `json:"data"`
	Meta    listMeta          `json:"meta"`
}

type pageLinks struct {
	First string `json:"first"`
	Last  string `json:"last"`
	// Prev is null on the first page.
	Prev *string `json:"prev"`
	// Next is null on the last page and past it.
	Next *string `json:"next"`
}

type listMeta struct {
	Page pageMeta `json:"page"`
}

type pageMeta struct {
	Current int `json:"current"`
	Size    int `json:"size"`
	Total   int `json:"total"`
	Last    int `json:"last"`
}

func listDocumentOf(page meeting.PageOfMeetings, asked listAsked) listDocument {
	resources := make([]meetingResource, 0, len(page.Meetings))
	for _, m := range page.Meetings {
		resources = append(resources, resourceOf(m))
	}

	current, size := asked.page.Number, asked.page.Size
	last := max(1, (page.Total+size-1)/size)
	links := pageLinks{First: asked.pathOfPage(1), Last: asked.pathOfPage(last)}
	if current > 1 {
		prev := asked.pathOfPage(min(current-1, last))
		links.Prev = &prev
	}
	if current < last {
		next := asked.pathOfPage(current + 1)
		links.Next = &next
	}

	return listDocument{
		JSONAPI: jsonAPIObject{Version: "1.1"},
		Links:   links,
		Data:    resources,
		Meta:    listMeta{Page: pageMeta{Current: current, Size: size, Total: page.Total, Last: last}},
	}
}

// pathOfPage leaves the brackets as they are, as the monolith's links do; no value in it
// needs encoding.
func (a listAsked) pathOfPage(number int) string {
	path := meetingsPath + "?" + workspaceParameter + "=" + a.workspaceID.String()
	if a.status != meeting.AnyStatus {
		path += "&" + statusParameter + "=" + string(a.status)
	}
	return path + fmt.Sprintf("&%s=%d&%s=%d", pageNumberParameter, number, pageSizeParameter, a.page.Size)
}
