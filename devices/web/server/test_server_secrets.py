import unittest

from server_secrets import select

HOUSE = {'OPENAI_API_KEY': 'a', 'HA_TOKEN': 'b', 'PEER_KEY': 'c', 'SIP_PASSWORD': 'd', 'WIFI_PASSWORD': 'e',
         'OPENAI_ADMIN_KEY': 'f', 'PHONE_PIN': 'g', 'SOMETHING_NEW': 'h'}


class Select(unittest.TestCase):
    def test_only_what_is_named(self):
        self.assertEqual(select(HOUSE, 'gate.example.org:1'),
                         {'OPENAI_API_KEY': 'a', 'HA_TOKEN': 'b', 'PEER_KEY': 'c', 'HOME_ENDPOINTS': 'gate.example.org:1'})

    def test_no_way_home(self):
        self.assertEqual(select(HOUSE), {'OPENAI_API_KEY': 'a'})


if __name__ == '__main__':
    unittest.main()
