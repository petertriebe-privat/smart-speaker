package tools

import "encoding/json"

// formats: the values of "format" JSON Schema defines (draft 2020-12).
var formats = map[string]bool{"date-time": true, "date": true, "time": true, "duration": true, "email": true,
	"idn-email": true, "hostname": true, "idn-hostname": true, "ipv4": true, "ipv6": true, "uri": true,
	"uri-reference": true, "iri": true, "iri-reference": true, "uuid": true, "uri-template": true,
	"json-pointer": true, "relative-json-pointer": true, "regex": true}

// CleanSchema leaves out every "format" that JSON Schema does not define. Home Assistant 2026.12
// writes "format": "lower" (its own coercion to lower case), and next to certain enums OpenAI
// answered that with HTTP 500 for the whole request: no request to the backend worked, whatever it
// was about (30.12.2026, hassio__get_logs). A format is a hint only; the server checks its arguments
// itself. A schema that is no JSON comes back as it is.
func CleanSchema(schema json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(schema, &v) != nil || !cleanFormats(v) {
		return schema
	}
	out, err := json.Marshal(v)
	if err != nil {
		return schema
	}
	return out
}

// cleanFormats: whether anything was left out of the schema v.
func cleanFormats(v any) bool {
	changed := false
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			changed = cleanFormats(e) || changed
		}
	case map[string]any:
		if f, ok := x["format"].(string); ok && !formats[f] {
			delete(x, "format")
			changed = true
		}
		for key, e := range x {
			switch key {
			case "default", "const", "enum", "examples": // values, not schemas
			default:
				changed = cleanFormats(e) || changed
			}
		}
	}
	return changed
}
