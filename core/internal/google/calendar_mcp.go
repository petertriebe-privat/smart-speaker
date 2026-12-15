package google

import (
	"errors"
	"log"
	"time"

	"echo-assistant/internal/prompts"
)

// The calendar over Google's Calendar MCP server (workspace.go). Its events have the REST API's
// shape (id, summary, start/end with date or dateTime, attendees, recurringEventId, transparency
// and availability), so describe and blocking read them as before. What differs:
//   - list_calendars gives id, summary, description and time zone only: no primary, selected,
//     hidden or access role. The main calendar is read without calendarId; the others are all the
//     user's calendar list has (hidden ones included). Whether one is the user's own comes with
//     its events (list_events' accessRole). The main calendar may come again under its address:
//     an event already seen is skipped.
//   - times are sent as local times without offset with timeZone = CALENDAR_TIMEZONE; the
//     answers' dateTime values are turned into local time here (localEvent).
//   - delete_event is on /mcp/v1 only (an approval by form elicitation): deleting stays on REST.

// calendarLabel: the name shown for a calendar; subscribed iCal calendars are often named by their
// URL: then "subscription <host>".
func calendarLabel(name string) string {
	if len(name) < 4 || name[:4] != "http" {
		return name
	}
	start := 0
	for i := 0; i+1 < len(name); i++ {
		if name[i] == '/' && name[i+1] == '/' {
			start = i + 2
			break
		}
	}
	end := len(name)
	for i := start; i < len(name); i++ {
		if name[i] == '/' {
			end = i
			break
		}
	}
	return "subscription " + name[start:end]
}

// mcpCalendars: the main calendar, then the others of the user's list (whether they are the user's
// own as far as known from their events).
func (a *Account) mcpCalendars(ws *Workspace) ([]calendar, error) {
	answer, err := ws.mcpCall("calendar", "list_calendars", map[string]any{"pageSize": 250})
	if err != nil {
		return nil, err
	}
	out := []calendar{mainCalendar()}
	a.cal.mu.Lock()
	defer a.cal.mu.Unlock()
	for _, item := range listOf(answer, "calendars", "items") {
		id := digS(item, "id")
		if id == "" || id == "primary" {
			continue
		}
		out = append(out, calendar{ID: id, Label: calendarLabel(digS(item, "summary")), Own: a.cal.own[id]})
	}
	return out, nil
}

// mcpListArgs: list_events for calendar c from start to end (exclusive), local times.
func mcpListArgs(c calendar, start, end time.Time, query string, size int) map[string]any {
	args := map[string]any{"startTime": localStamp(start), "endTime": localStamp(end),
		"timeZone": prompts.Text("CALENDAR_TIMEZONE"), "orderBy": "startTime", "pageSize": size,
		// what Google Calendar shows; without it list_events leaves out the contacts' birthdays
		"eventType": []string{"DEFAULT", "OUT_OF_OFFICE", "FOCUS_TIME", "FROM_GMAIL", "BIRTHDAY"}}
	if !c.Primary {
		args["calendarId"] = c.ID
	}
	if query != "" {
		args["fullText"] = query
	}
	return args
}

// mcpEvents: one page of c's events; c.Own is set from the answer's access role. more: there are
// more than size.
func (a *Account) mcpEvents(ws *Workspace, c *calendar, start, end time.Time, query string, size int) ([]map[string]any, bool, error) {
	answer, err := ws.mcpCall("calendar", "list_events", mcpListArgs(*c, start, end, query, size))
	if err != nil {
		return nil, false, err
	}
	if role := digS(answer, "accessRole"); role != "" {
		c.Own = c.Primary || role == "owner" || role == "writer"
		a.cal.mu.Lock()
		if a.cal.own == nil {
			a.cal.own = map[string]bool{}
		}
		a.cal.own[c.ID] = c.Own
		a.cal.mu.Unlock()
	}
	var events []map[string]any
	for _, item := range listOf(answer, "events", "items") {
		if m, ok := item.(map[string]any); ok && digS(m, "status") != "cancelled" {
			events = append(events, localEvent(m))
		}
	}
	return events, digS(answer, "nextPageToken") != "", nil
}

// mcpForEachEvent: forEachEvent over the MCP server. An event seen in an earlier calendar is
// skipped (the main calendar under its address, an invitation in two calendars). An error only if
// the main calendar failed or the daily limit is used up.
func (a *Account) mcpForEachEvent(ws *Workspace, all []calendar, start, end time.Time, query string, size int,
	found func(event map[string]any, c calendar)) (more bool, err error) {
	seen := map[string]bool{}
	for _, c := range all {
		if a.leftOut(c) {
			continue
		}
		events, cut, err := a.mcpEvents(ws, &c, start, end, query, size)
		if err != nil {
			if c.Primary || errors.Is(err, ErrDailyLimit) {
				return false, err
			}
			if policyRefusal(err) {
				a.leaveOut(c)
			}
			log.Printf("[Google] calendar %s: %v", c.Label, err)
			continue // a broken subscription must not hide the rest
		}
		for _, event := range events {
			key := digS(event, "id") + "|" + startKey(event)
			if seen[key] {
				continue
			}
			seen[key] = true
			found(event, c)
		}
		more = more || cut
	}
	return more, nil
}

// localEvent turns the dateTime of start and end into local time ("2026-09-28T09:00:00+02:00"),
// as the REST calls get it with timeZone.
func localEvent(event map[string]any) map[string]any {
	for _, key := range []string{"start", "end"} {
		m, _ := event[key].(map[string]any)
		if m == nil {
			continue
		}
		if s, _ := m["dateTime"].(string); s != "" {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				m["dateTime"] = t.In(time.Local).Format(time.RFC3339)
			}
		}
	}
	return event
}

// mcpTimes: start and end of a REST-shaped event (setTimes) as create/update_event's arguments.
func mcpTimes(event map[string]any, args map[string]any) {
	if day := digS(event, "start", "date"); day != "" {
		args["allDay"] = true
		args["startTime"] = day + "T00:00:00"
		args["endTime"] = digS(event, "end", "date") + "T00:00:00" // the day after the last (unverified)
	} else {
		args["allDay"] = false
		args["startTime"] = sub(digS(event, "start", "dateTime"), 0, 19)
		args["endTime"] = sub(digS(event, "end", "dateTime"), 0, 19)
	}
	args["timeZone"] = prompts.Text("CALENDAR_TIMEZONE")
}

// mcpCreate: create_event in the main calendar; the new event's id.
func mcpCreate(ws *Workspace, event map[string]any) (string, error) {
	args := map[string]any{"summary": event["summary"]}
	for _, key := range []string{"location", "description"} {
		if s, _ := event[key].(string); s != "" {
			args[key] = s
		}
	}
	mcpTimes(event, args)
	answer, err := ws.mcpCall("calendar", "create_event", args)
	if err != nil {
		return "", err
	}
	return digS(answer, "id"), nil
}

// mcpGet: get_event with local times; nil if there is none.
func mcpGet(ws *Workspace, id string) (map[string]any, error) {
	calendarID, eventID := splitEventID(id)
	args := map[string]any{"eventId": eventID}
	if calendarID != "primary" {
		args["calendarId"] = calendarID
	}
	answer, err := ws.mcpCall("calendar", "get_event", args)
	if err != nil {
		return nil, err
	}
	if digS(answer, "id") == "" {
		return nil, nil
	}
	return localEvent(answer), nil
}

// mcpUpdate: update_event with what differs between before and after (only the fields given
// change on Google's side).
func mcpUpdate(ws *Workspace, id string, before, after map[string]any) error {
	calendarID, eventID := splitEventID(id)
	args := map[string]any{"eventId": eventID}
	if calendarID != "primary" {
		args["calendarId"] = calendarID
	}
	for _, key := range []string{"summary", "location", "description"} {
		if digS(after, key) != digS(before, key) {
			args[key] = digS(after, key)
		}
	}
	if digS(after, "start", "date") != digS(before, "start", "date") ||
		digS(after, "start", "dateTime") != digS(before, "start", "dateTime") ||
		digS(after, "end", "date") != digS(before, "end", "date") ||
		digS(after, "end", "dateTime") != digS(before, "end", "dateTime") {
		mcpTimes(after, args)
	}
	_, err := ws.mcpCall("calendar", "update_event", args)
	return err
}
