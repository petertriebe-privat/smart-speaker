#pragma once

#include <Arduino.h>
#include <ArduinoJson.h>

// Automations in Home Assistant (tools create_home_automation, home_automations, find_entities),
// as core/internal/haautomations. Device control on a schedule or on sensors belongs there: HA
// runs it locally, also when the assistant or the internet is down. Uses HA's config API
// (/api/config/automation/config/<id>, as the HA UI does; needs an admin token). The assistant's
// own have ids that start with "<slug>_"; home_automations also changes, switches and deletes
// those the user made in HA's UI, after they confirmed it.
// To make the assistant speak or act, an automation fires the events jarvis_announce / jarvis_task
// (services/ha_events).
namespace automations {

// Registers the tools with the registry (assistant/tools). They block ~0.1-2 s (LAN).
void addTools();

}  // namespace automations
