package main

// read.go implements the read methods of the calendar plugin type:
// calendar.list_calendars (calendarList.list) and calendar.list_changes
// (events.list).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hanshuebner/herold/plugins/sdk"
)

const (
	// calendarListPageSize is the maxResults of calendarList.list, the
	// largest page the API serves.
	calendarListPageSize = 250
	// eventsPageSize is the maxResults of events.list. One page is one
	// calendar.list_changes answer, so the size keeps that answer well below
	// the JSON-RPC frame limit.
	eventsPageSize = 250
	// maxListResponseBytes bounds one page of a listing.
	maxListResponseBytes = 12 << 20
	// maxCalendarPages bounds the calendarList.list page loop.
	maxCalendarPages = 100
)

type apiCalendar struct {
	ID              string `json:"id"`
	Summary         string `json:"summary"`
	SummaryOverride string `json:"summaryOverride"`
	Description     string `json:"description"`
	TimeZone        string `json:"timeZone"`
	BackgroundColor string `json:"backgroundColor"`
	AccessRole      string `json:"accessRole"`
	Primary         bool   `json:"primary"`
	Deleted         bool   `json:"deleted"`
}

func (h *handler) CalendarListCalendars(ctx context.Context, in sdk.CalendarListCalendarsParams) (sdk.CalendarListCalendarsResult, error) {
	var res sdk.CalendarListCalendarsResult
	if in.AccessToken == "" {
		return res, sdk.NewKindError(sdk.KindUnauthorized, "no access token")
	}
	res.Calendars = []sdk.CalendarInfo{}
	q := url.Values{}
	q.Set("maxResults", strconv.Itoa(calendarListPageSize))
	// Calendars the user hid or removed stay in the answer, so the caller can
	// tell them apart from calendars it has never seen.
	q.Set("showHidden", "true")
	q.Set("showDeleted", "true")
	base := h.options().apiBaseURL + "/calendar/v3/users/me/calendarList?"
	for range maxCalendarPages {
		var page struct {
			Items         []apiCalendar `json:"items"`
			NextPageToken string        `json:"nextPageToken"`
		}
		if err := h.doLimited(ctx, http.MethodGet, base+q.Encode(), in.AccessToken, nil, &page, maxListResponseBytes); err != nil {
			return sdk.CalendarListCalendarsResult{}, err
		}
		for _, c := range page.Items {
			summary := c.SummaryOverride
			if summary == "" {
				summary = c.Summary
			}
			res.Calendars = append(res.Calendars, sdk.CalendarInfo{
				ID: c.ID, Summary: summary, Description: c.Description, TimeZone: c.TimeZone,
				Color: c.BackgroundColor, AccessRole: c.AccessRole, Primary: c.Primary, Deleted: c.Deleted,
			})
		}
		if page.NextPageToken == "" {
			return res, nil
		}
		q.Set("pageToken", page.NextPageToken)
	}
	return sdk.CalendarListCalendarsResult{}, sdk.NewKindError(sdk.KindTransient, "calendar list does not end")
}

func (h *handler) CalendarListChanges(ctx context.Context, in sdk.CalendarListChangesParams) (sdk.CalendarListChangesResult, error) {
	var res sdk.CalendarListChangesResult
	if in.AccessToken == "" {
		return res, sdk.NewKindError(sdk.KindUnauthorized, "no access token")
	}
	cal := in.CalendarID
	if cal == "" {
		cal = defaultCalendarID
	}
	q := url.Values{}
	q.Set("maxResults", strconv.Itoa(eventsPageSize))
	// The API requires the same query on the full read and on every read that
	// uses the sync token it returned.
	q.Set("showDeleted", "true")
	if in.SyncToken != "" {
		q.Set("syncToken", in.SyncToken)
	}
	if in.PageToken != "" {
		q.Set("pageToken", in.PageToken)
	}
	target := h.options().apiBaseURL + "/calendar/v3/calendars/" + url.PathEscape(cal) + "/events?" + q.Encode()
	var page struct {
		Items         []apiEvent `json:"items"`
		NextPageToken string     `json:"nextPageToken"`
		NextSyncToken string     `json:"nextSyncToken"`
	}
	err := h.doLimited(ctx, http.MethodGet, target, in.AccessToken, nil, &page, maxListResponseBytes)
	if err != nil {
		var se *statusKindError
		if errors.As(err, &se) && se.status == http.StatusGone {
			return res, sdk.NewKindError(sdk.KindSyncTokenExpired, "%s", se.kind.Msg)
		}
		return res, err
	}
	if page.NextPageToken == "" && page.NextSyncToken == "" {
		return res, sdk.NewKindError(sdk.KindTransient, "calendar API returned neither a page token nor a sync token")
	}
	res.NextPageToken = page.NextPageToken
	if page.NextPageToken == "" {
		res.NextSyncToken = page.NextSyncToken
	}
	res.Events = make([]sdk.CalendarChange, 0, len(page.Items))
	for _, ev := range page.Items {
		res.Events = append(res.Events, ev.change())
	}
	return res, nil
}
