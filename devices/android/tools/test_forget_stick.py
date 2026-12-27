"""Offline test of forget_stick.py; python3 -m unittest test_forget_stick"""
import json
import unittest

import forget_stick


def stick(device, name, status, model="Fire TV"):
    config = {"availability_topic": f"jarvis/{device}/status",
              "device": {"identifiers": [device], "name": name, "model": model}}
    return {f"homeassistant/sensor/{device}/state/config": json.dumps(config),
            f"jarvis/{device}/status": status, f"jarvis/{device}/state": "idle"}


class ForgetStickTest(unittest.TestCase):
    def test_the_offline_stick_of_the_room(self):
        retained = {**stick("jarvis_tv_old", "Jarvis TV Wohnzimmer", "offline"),
                    **stick("jarvis_tv_new", "Jarvis TV Wohnzimmer", "online"),
                    **stick("jarvis_tv_bed", "Jarvis TV Schlafzimmer", "offline"),
                    **stick("jarvis_tv_phone", "Jarvis TV Wohnzimmer", "offline", model="Phone"),
                    **stick("jarvis_8871", "Jarvis Wohnzimmer", "offline", model="Echo Gen 1")}
        self.assertEqual(forget_stick.former(retained, "Wohnzimmer"), {"jarvis_tv_old": "jarvis/jarvis_tv_old"})
        self.assertEqual(forget_stick.topics(retained, "jarvis_tv_old", "jarvis/jarvis_tv_old"),
                         ["homeassistant/sensor/jarvis_tv_old/state/config",
                          "jarvis/jarvis_tv_old/state", "jarvis/jarvis_tv_old/status"])

    def test_a_name_of_its_own(self):
        retained = {**stick("jarvis_tv_a", "Beamer", "offline"),
                    **stick("jarvis_tv_b", "Jarvis TV Wohnzimmer", "offline")}
        self.assertEqual(list(forget_stick.former(retained, "Wohnzimmer", "Beamer")), ["jarvis_tv_a"])

    def test_other_integrations_and_an_unknown_state_are_left_alone(self):
        retained = {"homeassistant/sensor/x/y/config": "{}", "homeassistant/sensor/x/z/config": "no json",
                    "homeassistant/sensor/x/l/config": "[]",
                    **stick("jarvis_tv_old", "Jarvis TV Wohnzimmer", "offline")}
        del retained["jarvis/jarvis_tv_old/status"]
        self.assertEqual(forget_stick.former(retained, "Wohnzimmer"), {})


if __name__ == "__main__":
    unittest.main()
