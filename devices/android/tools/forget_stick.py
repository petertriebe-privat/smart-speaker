"""Remove a Fire TV stick's former Home Assistant device, left behind by a factory reset.

Usage: python devices/android/tools/forget_stick.py <room> [name] [--dry-run]

The assistant on a stick is a Home Assistant device by the stick's Android id (core's
haDeviceID), and a factory reset gives the stick a new one: the old device would stay in Home
Assistant for good, and the new one's entities would get "_2". install.sh runs this before it
installs the app on a stick that does not have it. Only a Fire TV with the same name that is
offline is removed: its retained MQTT discovery (Home Assistant then drops the device) and states.
A stick that was only switched off announces itself again when it starts.
Needs paho-mqtt (pip install paho-mqtt) and the broker from local/secrets.json.
"""
import json
import os
import sys
import time
import urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
SECRETS = os.path.join(HERE, "..", "..", "..", "local", "secrets.json")
CONFIGS = "homeassistant/+/+/+/config"


def former(retained, room, name=""):
    """{device id: topic prefix of its states} of the offline sticks with this name.

    retained: {topic: payload} of the discovery configs and the assistant's topics."""
    found = {}
    for topic, payload in retained.items():
        part = topic.split("/")
        if part[0] != "homeassistant" or part[-1] != "config":
            continue
        try:
            config = json.loads(payload)
            device, status = config["device"], config["availability_topic"]
            named = device["name"] == name if name else device["name"].endswith(" TV " + room)
            ours = device["model"] == "Fire TV" and device["identifiers"] == [part[2]]
        except (ValueError, KeyError, TypeError, AttributeError):
            continue  # another integration's
        prefix, _, last = status.rpartition("/")
        if (ours and named and "_tv_" in part[2] and last == "status"
                and prefix.endswith("/" + part[2]) and retained.get(status) == "offline"):
            found[part[2]] = prefix
    return found


def topics(retained, device, prefix):
    """The device's retained topics, its discovery first: Home Assistant drops it at once."""
    configs = [t for t in retained if t.startswith("homeassistant/") and t.split("/")[2:3] == [device]]
    return sorted(configs) + sorted(t for t in retained if t.startswith(prefix + "/"))


def main():
    import paho.mqtt.client as mqtt

    dry = "--dry-run" in sys.argv
    args = [a for a in sys.argv[1:] if a != "--dry-run"]
    if not args:
        sys.exit("usage: forget_stick.py <room> [name] [--dry-run]")
    with open(SECRETS, encoding="utf-8") as f:
        s = json.load(f)
    u = urllib.parse.urlparse(s["MQTT_URL"])
    retained, subscribed = {}, []

    def on_message(_client, _userdata, m):
        if m.retain:
            retained[m.topic] = m.payload.decode("utf-8", "replace")

    def on_connect(client, _userdata, _flags, reason, _properties):
        if not reason.is_failure:
            client.subscribe([(CONFIGS, 0), ("jarvis/#", 0)])

    c = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2)
    c.username_pw_set(s.get("MQTT_USER"), s.get("MQTT_PASSWORD"))
    c.on_message, c.on_connect = on_message, on_connect
    c.on_subscribe = lambda *_: subscribed.append(True)
    c.connect(u.hostname, u.port or 1883)
    c.loop_start()
    deadline = time.time() + 10
    while not subscribed and time.time() < deadline:
        time.sleep(0.1)
    if not subscribed:
        sys.exit("the MQTT broker refused the login or did not answer")
    time.sleep(3)  # the retained messages follow the subscription
    for device, prefix in former(retained, *args[:2]).items():
        old = topics(retained, device, prefix)
        print(f"{'would remove' if dry else 'removing'} the former Home Assistant device {device} ({len(old)} topics)")
        if not dry:
            for t in old:
                c.publish(t, b"", 1, True).wait_for_publish(10)
    c.disconnect()
    c.loop_stop()


if __name__ == "__main__":
    main()
