package main

import (
	"echo-assistant/internal/tools"
)

// notify_phone (#75): a card as a notification on the user's phone (the phone app, also on the car's
// screen); a tap opens it in the assistant's console. From any the assistant: the phones take it over MQTT
// (screen.Notify), their screen on or off. (Research in the background: background.go.)

func (d *device) addLaterTools() {
	d.registry.Add(tools.Tool{
		Name: "notify_phone",
		Description: "Sends a notification with a card to the user's phone (the assistant's app; in the car on its screen " +
			"too): title, a short text, and what a tap opens. For what they want to see on the phone at a glance " +
			"('schick mir das Wetter aufs Handy'). Long texts, links and lists to keep: send_telegram or " +
			"send_whatsapp; files: send_file. Choose kind and blocks by the templates in the description of " +
			"show_on_screen.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"title": {"type": "string"}, "text": {"type": "string", "description": "one to three sentences"},
                           "kind": {"type": "string", "description": "the card's kind as for show_on_screen (info, list, weather, calendar, route, search …)"},
                           "blocks": {"type": "array", "items": {"type": "object"}, "description": "optional: the card's blocks as for show_on_screen"}},
            "required": ["title", "text"]}`,
		Channels: tools.Everywhere,
		Run: func(args map[string]any, ctx tools.Context) string {
			card := map[string]any{"kind": "info", "title": tools.String(args, "title"), "text": tools.String(args, "text")}
			if k := tools.String(args, "kind"); k != "" {
				card["kind"] = k
			}
			if b, ok := args["blocks"].([]any); ok && len(b) > 0 {
				card["blocks"] = b
			}
			if n := d.svc.screens.Notify(card); n == 0 {
				return "Error: no phone with the assistant's app is online"
			}
			return "Sent to the phone"
		},
	})
}
