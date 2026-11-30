import unittest

import harvest

SILENT = {"kind": "hit", "peer": 0, "answered": "here", "heard_user": False, "tools": 0, "silent": True}


def verdicts(records, sessions=()):
    clips = {c: c for c in records}
    return harvest.auto_verdicts(clips, records, sessions)


class AutoVerdicts(unittest.TestCase):
    def test_nobody_spoke_is_negative(self):
        clip = "echo/20261129-120000_hit_80_quiet_silent.wav"
        self.assertEqual(verdicts({clip: SILENT})[clip], "negative")

    def test_quick_text_is_never_an_automatic_negative(self):
        # before 29.11.2026 heard_user stayed false when the quick transcription took the words to GPT Live
        clip = "echo/20261129-120000_hit_80_quiet_silent.wav"
        self.assertEqual(verdicts({clip: dict(SILENT, quick="Wie wird das Wetter morgen?")})[clip], "review")

    def test_a_conversation_after_it_is_never_an_automatic_negative(self):
        clip = "echo/20261129-120000_hit_80_quiet_silent.wav"
        t = harvest.clip_time("20261129-120000")
        self.assertEqual(verdicts({clip: SILENT}, {t + 40: "a conversation"})[clip], "review")
        self.assertEqual(verdicts({clip: SILENT}, {t + 600: "later"})[clip], "negative")

    def test_a_request_done_is_positive_whatever_the_name(self):
        clip = "echo/20261129-120000_hit_80_quiet_silent.wav"
        self.assertEqual(verdicts({clip: dict(SILENT, quick="Licht an", done="light")})[clip], "positive")

    def test_a_request_soon_after_is_never_negative(self):
        first = "echo/20261129-120000_hit_80_quiet_silent.wav"
        second = "echo/20261129-120030_hit_85_quiet.wav"
        v = verdicts({first: SILENT, second: dict(SILENT, heard_user=True, tools=1)})
        self.assertEqual((v[first], v[second]), ("review", "positive"))


if __name__ == "__main__":
    unittest.main()
