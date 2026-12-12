import unittest

import manage


class PublicContributionOptionsTest(unittest.TestCase):
    def test_explicit_options_preserve_defaults(self):
        self.assertEqual(manage.runtime_compatibility_env({}), {})
        opts = {
            "DNFBRIDGE_HOTKEY_ACCOUNT_SYNC": "on",
            "DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT": "raid",
            "DNFBRIDGE_BASTET_ORDEAL_ENABLED": "on",
            "DNFBRIDGE_GUILD_LEVEL_LADDER": "0,100,450",
        }
        self.assertEqual(manage.runtime_compatibility_env({"runtime_compatibility": opts}), opts)

    def test_reject_invalid_values(self):
        for key, values in {
            "DNFBRIDGE_HOTKEY_ACCOUNT_SYNC": ["all"],
            "DNFBRIDGE_RAID_CLEAR_ANNOUNCEMENT": ["on", "yes"],
            "DNFBRIDGE_BASTET_ORDEAL_ENABLED": ["raid", "all", "invalid"],
            "DNFBRIDGE_GUILD_LEVEL_LADDER": ["0", "1,2", "0,0", "0,5,4", "0,1.2", "0,4294967296"],
        }.items():
            for value in values:
                with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                    manage.runtime_compatibility_env({"runtime_compatibility": {key: value}})
