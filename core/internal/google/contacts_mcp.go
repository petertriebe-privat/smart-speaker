package google

import (
	"strings"
)

// Contact search over Google's People MCP server (/mcp/v1: People has no v1self and needs no
// elicitation). Its tools are read only (get_user_profile, search_contacts,
// search_directory_people): birthdays over all contacts, saving and deleting contacts and the
// caller directory (all connections with their numbers) stay on REST (the REST client).
// search_contacts takes "query" and "maxResults" (at most 30) and answers, as seen 2026-12-03,
// results[] with only "name" (the display name): no numbers, addresses or birthdays. So
// find_contact uses it only once REST is no longer allowed (contacts.go); the answer is also read
// in the REST shape (results[].person with names, phoneNumbers ...) and a flat one (displayName).

// mcpFindContact: the text of find_contact.
func mcpFindContact(ws *Workspace, query string) (string, error) {
	answer, err := ws.mcpCall("people", "search_contacts", map[string]any{"query": query, "maxResults": 10})
	if err != nil {
		return "", err
	}
	results := listOf(answer, "results", "contacts", "people", "persons")
	if len(results) == 0 {
		return "No contact found for \"" + query + "\" (try the first or last name).", nil
	}
	text := "Contacts for \"" + query + "\":\n"
	for _, result := range results {
		person := result
		if p := dig(result, "person"); p != nil {
			person = p
		}
		name := digS(person, "names", 0, "displayName")
		if name == "" {
			name = digS(person, "displayName")
		}
		if name == "" && !strings.HasPrefix(digS(person, "name"), "people/") { // the answer seen
			name = digS(person, "name")
		}
		if name == "" {
			name = "(no name)"
		}
		text += "- " + name
		if nick := digS(person, "nicknames", 0, "value"); nick != "" {
			text += " (" + nick + ")"
		}
		var details []string
		for _, phone := range listOf(asMap(person), "phoneNumbers", "phones") {
			if s, ok := phone.(string); ok {
				details = append(details, "phone "+s)
			} else {
				details = append(details, strings.TrimSpace("phone "+digS(phone, "type")+" "+digS(phone, "value")))
			}
		}
		for _, mail := range listOf(asMap(person), "emailAddresses", "emails") {
			if s, ok := mail.(string); ok {
				details = append(details, "mail "+s)
			} else {
				details = append(details, "mail "+digS(mail, "value"))
			}
		}
		if born := birthday(dig(person, "birthdays", 0, "date")); born != "" {
			details = append(details, "birthday "+born)
		}
		if len(details) > 0 {
			text += ": " + strings.Join(details, ", ")
		}
		if id := digS(person, "resourceName"); id != "" {
			text += " [id " + id + "]"
		}
		text += "\n"
	}
	return text, nil
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}
