package homeassistant

import "testing"

// Home Assistant's administration is searched, what changes it is not offered, and what the house
// needs daily, exposed scripts too, is in every request.
func TestAdminTools(t *testing.T) {
	for name, want := range map[string]struct {
		space  string
		writes bool
	}{
		"hassio__get_logs":               {"home_assistant_hassio", false},
		"automation__list_automations":   {"home_assistant_automation", false},
		"search__search":                 {"home_assistant_search", false},
		"homeassistant__render_template": {"home_assistant_homeassistant", false},
		"system_health__get_system_info": {"home_assistant_system_health", false},
		"config__delete_area":            {"home_assistant_config", true},
		"config__reload_config_entry":    {"home_assistant_config", true},
		"energy__update_preferences":     {"home_assistant_energy", true},
		"homeassistant__call_action":     {"home_assistant_homeassistant", true},
		"repairs__start_fix_flow":        {"home_assistant_repairs", true},
		"intent__HassTurnOn":             {},
		"homeassistant__GetLiveContext":  {},
		"todo__get_items":                {},
		"assist_satellite__broadcast":    {},
		"script__good_night":             {},
		"HassTurnOff":                    {},
		"calendar_get_events":            {},
	} {
		if space, _ := group(name); space != want.space || adminWrites(name) != want.writes {
			t.Errorf("%s: namespace %q, writes %v", name, space, adminWrites(name))
		}
	}
}
