#include "services/ha_automations.h"

#include <HTTPClient.h>
#include <time.h>
#include <vector>

#include "assistant/tools.h"
#include "config.h"
#include "system/name.h"
#include "services/home_assistant.h"

namespace automations {
namespace {

// The ids of the automations the assistant made: the slug of its name and _ (jarvis_ by default).
String idPrefix() { return name::slug() + "_"; }
constexpr size_t ENTITY_HITS = 40;

constexpr size_t MAX_SHOWN = 8000;

// Every automation in Home Assistant, the assistant's and the user's: entity id, alias, config id,
// state, last run.
std::vector<JsonDocument> allAutomations(String& error)
{
    std::vector<JsonDocument> found;
    JsonDocument states;
    const int status = ha::states("automation", "", 500, states);  // not /api/states (#85)
    if (status != 200) {
        error = ha::failure(status, states);
        return found;
    }
    for (JsonObjectConst entity : states.as<JsonArrayConst>()) {
        if (!String(entity["entity_id"] | "").startsWith("automation.")) continue;
        found.emplace_back();
        found.back().set(entity);
    }
    return found;
}

// A config id as HA makes them (digits, letters, _ - .): it goes into the URL.
bool validId(const String& id)
{
    if (id.isEmpty() || id.length() > 128) return false;
    for (char c : id)
        if (!isalnum((unsigned char)c) && c != '_' && c != '-' && c != '.') return false;
    return true;
}

// An automation's stored config; "" or the error text.
String config(const String& id, JsonDocument& config)
{
    const int status = ha::rest("GET", "/api/config/automation/config/" + id, "", config);
    if (status == 404) return "Error: no automation with the id " + id + " in Home Assistant's automations.yaml (list gives the ids)";
    if (status != 200) return ha::failure(status, config);
    if (!config.is<JsonObject>()) return "Error: Home Assistant sent no config for " + id;
    return "";
}

// Whether a config holds a list under the new key or the one before HA 2024.10 (trigger, action).
bool listOf(JsonObjectConst config, const char* key)
{
    return config[String(key) + "s"].is<JsonArrayConst>() || config[key].is<JsonArrayConst>();
}

String create(JsonObjectConst arguments)
{
    const String alias = arguments["alias"] | "";
    JsonDocument config;
    if (alias.isEmpty()) return "Error: give an alias";
    if (deserializeJson(config, arguments["config"] | "") || !config.is<JsonObject>())
        return "Error: config is not a JSON object";
    if (!config["triggers"].is<JsonArray>() || !config["actions"].is<JsonArray>())
        return "Error: config needs triggers and actions (lists)";
    const String id = String(idPrefix()) + String((unsigned long)time(nullptr));
    config["id"] = id;
    config["alias"] = ASSISTANT_NAME ": " + alias;
    config["description"] = String(arguments["description"] | "") + " (created by the assistant)";
    if (!config["mode"].is<const char*>()) config["mode"] = "single";
    String payload;
    serializeJson(config, payload);
    JsonDocument response;
    const int status = ha::rest("POST", "/api/config/automation/config/" + id, payload, response);
    Serial.printf("[Automations] %s: HTTP %d %s\n", id.c_str(), status, payload.c_str());
    if (status != 200) return ha::failure(status, response) + ". Check the config and try again.";
    return "Created: \"" ASSISTANT_NAME ": " + alias + "\" (" + id + "). Home Assistant runs it by itself from now on.";
}

// Every automation, the assistant's marked; one without an id (YAML by hand) says it cannot be changed.
String list()
{
    String error;
    const std::vector<JsonDocument> found = allAutomations(error);
    if (error.length()) return error;
    if (found.empty()) return "No automations in Home Assistant.";
    String text;
    for (const JsonDocument& entity : found) {
        const String id = entity["attributes"]["id"] | "";
        text += "- " + String(entity["attributes"]["friendly_name"] | "") + " [" +
                (id.length() ? id : String("no id: only in Home Assistant's YAML, not changeable here")) + "], " +
                (strcmp(entity["state"] | "", "on") ? "aus" : "aktiv");
        if (id.startsWith(idPrefix())) text += ", by the assistant";
        const String last = entity["attributes"]["last_triggered"] | "";
        text += last.length() ? ", last " + last.substring(0, 16) + "\n" : ", never triggered\n";
    }
    return text;
}

String show(const String& id)
{
    JsonDocument stored;
    const String error = config(id, stored);
    if (error.length()) return error;
    String text;
    serializeJson(stored, text);
    if (text.length() > MAX_SHOWN) text = text.substring(0, MAX_SHOWN) + "… (cut; too long to change here)";
    return text;
}

// Replaces an automation's config, keeping its id; alias and description stay unless given.
String update(JsonObjectConst arguments)
{
    const String id = arguments["id"] | "";
    const String raw = arguments["config"] | "";
    String alias = arguments["alias"] | "";
    String description = arguments["description"] | "";
    if (raw.isEmpty() && alias.isEmpty() && description.isEmpty()) return "Error: give the new config, alias or description";
    JsonDocument stored;
    const String error = config(id, stored);
    if (error.length()) return error;
    JsonDocument changed;
    if (raw.length()) {
        if (deserializeJson(changed, raw) || !changed.is<JsonObject>()) return "Error: config is not a JSON object";
        if (!listOf(changed.as<JsonObjectConst>(), "trigger") || !listOf(changed.as<JsonObjectConst>(), "action"))
            return "Error: config needs triggers and actions (lists); show gives the current one";
        for (const char* key : {"alias", "description", "mode"})
            if (changed[key].isNull() && !stored[key].isNull()) changed[key] = stored[key];
    } else {
        changed.set(stored);
    }
    const bool own = id.startsWith(idPrefix());
    if (alias.length()) {
        if (own && !alias.startsWith(ASSISTANT_NAME ": ")) alias = ASSISTANT_NAME ": " + alias;
        changed["alias"] = alias;
    }
    if (description.length()) changed["description"] = own ? description + " (created by the assistant)" : description;
    changed["id"] = id;
    String payload;
    serializeJson(changed, payload);
    JsonDocument response;
    const int status = ha::rest("POST", "/api/config/automation/config/" + id, payload, response);
    Serial.printf("[Automations] update %s: HTTP %d %s\n", id.c_str(), status, payload.c_str());
    if (status != 200) return ha::failure(status, response) + ". Check the config and try again.";
    return "Changed: \"" + String(changed["alias"] | "") + "\" (" + id + "). Home Assistant runs the new version from now on.";
}

// Turns an automation on or off (it stays, only does nothing while off).
String switchOn(const String& id, bool on)
{
    String error;
    const std::vector<JsonDocument> found = allAutomations(error);
    if (error.length()) return error;
    for (const JsonDocument& entity : found) {
        if (id != (entity["attributes"]["id"] | "")) continue;
        JsonDocument body, response;
        body["entity_id"] = entity["entity_id"];
        String payload;
        serializeJson(body, payload);
        const int status = ha::rest("POST", String("/api/services/automation/") + (on ? "turn_on" : "turn_off"), payload,
                                    response);
        if (status != 200) return ha::failure(status, response);
        return "Automation \"" + String(entity["attributes"]["friendly_name"] | "") + "\" is " +
               (on ? "on again." : "off (kept; enable turns it on again).");
    }
    return "Error: no automation with the id " + id + " (list gives the ids)";
}

String remove(const String& id)
{
    JsonDocument stored;
    const String error = config(id, stored);
    if (error.length()) return error;
    JsonDocument response;
    const int status = ha::rest("DELETE", "/api/config/automation/config/" + id, "", response);
    if (status != 200) return ha::failure(status, response);
    return "Automation " + id + " deleted.";
}

// The tool home_automations.
String manage(JsonObjectConst arguments)
{
    const String action = arguments["action"] | "";
    const String id = arguments["id"] | "";
    if (action == "list") return list();
    if (!validId(id)) return "Error: give the automation's id as list shows it";
    if (action == "show") return show(id);
    if (action == "update") return update(arguments);
    if (action == "enable" || action == "disable") return switchOn(id, action == "enable");
    if (action == "delete") return remove(id);
    return "Error: action is list, show, update, enable, disable or delete";
}

// entity_ids for automations: GetLiveContext gives names, HA's config needs ids.
String findEntities(const String& query, const String& domain)
{
    JsonDocument states;
    // HA filters by domain and query (not /api/states, #85); one more than shown tells of more hits
    const int status = ha::states(domain, query, ENTITY_HITS + 1, states);
    if (status != 200) return ha::failure(status, states);
    String wanted = query;
    wanted.toLowerCase();
    String text;
    size_t hits = 0;
    for (JsonObjectConst entity : states.as<JsonArrayConst>()) {
        const String id = entity["entity_id"] | "";
        const String name = entity["attributes"]["friendly_name"] | "";
        if (domain.length() && !id.startsWith(domain + ".")) continue;
        String haystack = id + " " + name;
        haystack.toLowerCase();
        if (wanted.length() && haystack.indexOf(wanted) < 0) continue;
        if (++hits > ENTITY_HITS) {
            text += "… (mehr Treffer, genauer suchen)\n";
            break;
        }
        text += id + " = " + name + " (" + (entity["state"] | "") + ")\n";
    }
    return text.length() ? text : "No matching entities.";
}

}  // namespace

void addTools()
{
    if (!ha::configured()) return;
    using tools::Tool;
    tools::add(Tool{
        "create_home_automation",
        tools::keep(String("Creates a permanent automation in Home Assistant, after the user confirmed it: recurring device "
        "control at a time, at sunrise/sunset or when a sensor or device changes. HA runs it locally from "
        "then on; a time trigger fires every day. Never for one-off or delayed actions ('in a minute', "
        "'tomorrow once'): use create_task. config is the automation as JSON in Home Assistant's format "
        "with triggers, optional conditions, actions and mode, e.g. "
        "{\"triggers\":[{\"trigger\":\"time\",\"at\":\"19:00:00\"}],\"conditions\":[],"
        "\"actions\":[{\"action\":\"light.turn_on\",\"target\":{\"entity_id\":\"light.x\"}}],"
        "\"mode\":\"single\"}. Sunset: {\"trigger\":\"sun\",\"event\":\"sunset\",\"offset\":\"-00:15:00\"}; "
        "state: {\"trigger\":\"state\",\"entity_id\":\"...\",\"to\":\"off\",\"for\":\"00:05:00\"}; weekdays: "
        "condition {\"condition\":\"time\",\"weekday\":[\"mon\",\"tue\"]}. Get entity_ids with find_entities "
        "first. To make " ASSISTANT_NAME " speak: action {\"event\":\"") + name::slug() + "_announce\",\"event_data\":{\"text\":\"...\"}}; "
        "to make it think and act (search, mail, summarize): {\"event\":\"" + name::slug() + "_task\","
        "\"event_data\":{\"title\":\"...\",\"instruction\":\"...\",\"deliver\":\"speak\"}} "
        "(deliver: speak, email, both, telegram, none); to make it talk WITH whoever is there (greet them "
        "and ask, wait for the answer): {\"event\":\"" + name::slug() + "_conversation\",\"event_data\":{\"text\":\"...\"}} "
        "(text: the occasion and what to say or ask, in German; optional person: a household name; "
        "insist: true keeps at it until someone answers)."),
        R"json({"type": "object", "additionalProperties": false,
            "properties": {
              "alias": {"type": "string", "description": "short German name"},
              "description": {"type": "string", "description": "what it does, in German"},
              "config": {"type": "string", "description": "the automation as a JSON object (string)"}},
            "required": ["alias", "description", "config"]})json",
        [](JsonObjectConst arguments, const tools::Context&) { return create(arguments); }, 0, tools::Everywhere});
    tools::add(Tool{
        "home_automations",
        "The automations that exist in Home Assistant, the assistant's and those the user made in "
        "Home Assistant: list (name, id, on or off, last run), show (one's config as JSON), update (replace "
        "its config: show first, change what was asked, send the whole config back), enable, disable "
        "(keeps it, does nothing while off), delete. Change, switch off or delete only what the user "
        "asked for, after they confirmed it; one the user made only when they named it.",
        R"json({"type": "object", "additionalProperties": false,
            "properties": {
              "action": {"type": "string", "enum": ["list", "show", "update", "enable", "disable", "delete"]},
              "id": {"type": "string", "description": "the id from list; '' for list"},
              "config": {"type": "string", "description": "update: the whole new automation as a JSON object (string), as create_home_automation; '' keeps it"},
              "alias": {"type": "string", "description": "update: a new short German name; '' keeps it"},
              "description": {"type": "string", "description": "update: what it does now, in German; '' keeps it"}},
            "required": ["action", "id", "config", "alias", "description"]})json",
        [](JsonObjectConst arguments, const tools::Context&) { return manage(arguments); }, 0, tools::Everywhere});
    tools::add(Tool{
        "find_entities",
        "Finds Home Assistant entity_ids (light.*, switch.*, sensor.*, binary_sensor.*, ...) by name, for "
        "create_home_automation.",
        R"json({"type": "object", "additionalProperties": false,
            "properties": {
              "query": {"type": "string", "description": "part of the name or id, e.g. 'wohnzimmer'; '' for all of a domain"},
              "domain": {"type": "string", "description": "optional: light, switch, sensor, binary_sensor, ...; '' for all"}},
            "required": ["query"]})json",
        [](JsonObjectConst arguments, const tools::Context&) {
            return findEntities(arguments["query"] | "", arguments["domain"] | "");
        },
        0, tools::Everywhere});
}

}  // namespace automations
