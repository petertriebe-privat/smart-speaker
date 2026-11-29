package google

import (
	"errors"
	"strings"
)

// The tables' values over Google's Sheets MCP server (workspace.go): get_values, update_values and
// append_values take the same spreadsheet id and A1 range as the REST API's values calls. Which
// sheet is meant is still found in the Drive folder Jarvis/Tabellen (the REST client: the folder
// is the assistant's storage, see drive.go), and a new sheet is made there the same way. The MCP
// tools have no valueInputOption: whether a typed "05.10.2026" or "=A1*2" becomes a date or a
// formula as with USER_ENTERED is unverified.

// mcpSheets maps one values call of sheets() to the MCP tool; out gets the tool's answer (the
// REST shape: values, updates.updatedRange).
func mcpSheets(ws *Workspace, method, path string, in, out any) error {
	id, rest, ok := strings.Cut(path, "/values/")
	if !ok || id == "" {
		return errors.New("Error: not a values call: " + path)
	}
	cell, _, _ := strings.Cut(rest, "?")
	args := map[string]any{"spreadsheetId": id}
	tool := ""
	switch {
	case method == "GET":
		tool = "get_values"
		args["range"] = cell
	case method == "POST" && strings.HasSuffix(cell, ":append"):
		tool = "append_values"
		args["range"] = strings.TrimSuffix(cell, ":append")
	case method == "PUT":
		tool = "update_values"
		args["range"] = cell
	default:
		return errors.New("Error: no MCP tool for " + method + " " + path)
	}
	if body, ok := in.(map[string]any); ok {
		args["values"] = body["values"]
	}
	answer, err := ws.mcpCall("sheets", tool, args)
	if err != nil {
		return err
	}
	if tool == "append_values" && digS(answer, "updates", "updatedRange") == "" {
		if r := digS(answer, "updatedRange"); r != "" { // a flat answer (unverified which)
			answer["updates"] = map[string]any{"updatedRange": r}
		}
	}
	if m, ok := out.(*map[string]any); ok {
		*m = answer
	}
	return nil
}
