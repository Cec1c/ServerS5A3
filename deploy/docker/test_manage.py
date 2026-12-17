import ipaddress
from argparse import Namespace
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import manage


class DeploymentBoundaries(unittest.TestCase):
    def test_diagnostic_udp_default_and_enabled_mapping(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            config = self.gm_config()
            manage.generate(config, {"ports": [10006]})
            compose_path = Path(directory) / "compose.json"
            baseline = json.loads(compose_path.read_text())["services"]["server"]["ports"]
            for value in (0, 30064):
                manage.generate(config | {"diag_udp_echo_port": value}, {"ports": [10006]})
                ports = json.loads(compose_path.read_text())["services"]["server"]["ports"]
                env = dict(line.split("=", 1) for line in (Path(directory) / "server.env").read_text().splitlines())
                self.assertEqual(ports, baseline + (["192.168.1.50:30064:30064/udp"] if value else []))
                self.assertEqual(env.get("DNFBRIDGE_DIAG_UDP_ECHO_PORT"), "30064" if value else None)

    def test_diagnostic_udp_conflicts_fail_before_writes(self):
        cases = [None, False, True, "30064", 30064.0, -1, 1, 1023, 65536,
                 7001, 17002, 18111, 3306, 10006, 30000, 30063, 18080]
        for value in cases:
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory:
                with patch.object(manage, "RUNTIME", Path(directory)), self.assertRaisesRegex(ValueError, "diag_udp_echo_port"):
                    manage.generate(self.gm_config() | {"diag_udp_echo_port": value, "gm_port": 18080}, {"ports": [10006]})
                self.assertEqual(list(Path(directory).iterdir()), [])
        for count in (64, 128, 1024):
            config = {"diag_udp_echo_port": 30000 + count - 1}
            with self.assertRaises(ValueError):
                manage.diagnostic_udp_echo_port(config, {"ports": []}, 7001, count)
            config["diag_udp_echo_port"] += 1
            self.assertEqual(manage.diagnostic_udp_echo_port(config, {"ports": []}, 7001, count), 30000 + count)
        for port in (1024, 65535):
            self.assertEqual(manage.diagnostic_udp_echo_port({"diag_udp_echo_port": port}, {"ports": []}, 7001, 64), port)
        with self.assertRaises(ValueError):
            manage.diagnostic_udp_echo_port({"diag_udp_echo_port": 32000}, {"ports": []}, 32000, 64)

    def test_pprof_opt_in_pool_defaults_and_loopback_admin(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            cfg = self.gm_config()
            for enabled in (False, True):
                manage.generate(cfg | {"debug_pprof_enabled": enabled}, {"ports": [10006]})
                config = (Path(directory) / "server/configs/dnfbridge.toml").read_text()
                self.assertEqual("pprof_enabled = true" in config, enabled)
                logic = (Path(directory) / "server/configs/dnf/logic.toml").read_text()
                self.assertIn("mysql_max_open_conns = 64", logic)
                self.assertIn("mysql_max_idle_conns = 64", logic)
                ports = json.loads((Path(directory) / "compose.json").read_text())["services"]["server"]["ports"]
                self.assertEqual([p for p in ports if ":18111/tcp" in p], ["127.0.0.1:18111:18111/tcp"])
            manage.generate(self.gm_config() | {"mysql_max_open_conns": 96, "mysql_max_idle_conns": 12}, {"ports": [10006]})
            logic = (Path(directory) / "server/configs/dnf/logic.toml").read_text()
            self.assertIn("mysql_max_open_conns = 96", logic)
            self.assertIn("mysql_max_idle_conns = 12", logic)
            for invalid in ({"debug_pprof_enabled": "true"}, {"debug_pprof_enabled": 1},
                            {"mysql_max_open_conns": 0}, {"mysql_max_open_conns": True},
                            {"mysql_max_idle_conns": -1}, {"mysql_max_idle_conns": 65}):
                with self.assertRaises(ValueError):
                    manage.generate(self.gm_config() | invalid, {"ports": [10006]})
            with self.assertRaises(ValueError):
                manage.generate(self.gm_config(), {"ports": [10006, 18111]})

    def test_performance_resource_budget_and_small_deployment(self):
        self.assertEqual(manage.performance_resource_config({}), {})
        budget = manage.performance_resource_config({"performance_profile": "shared-4c-16g"})
        self.assertEqual(budget["go_memory_limit"], "8GiB")
        self.assertEqual(budget["database_memory_limit"], "3g")
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            manage.generate(self.gm_config() | budget, {"ports": [10006]})
            compose = json.loads((Path(directory) / "compose.json").read_text())
            self.assertIn("--innodb-buffer-pool-size=1g", compose["services"]["db"]["command"])
            self.assertIn("GOMEMLIMIT=8GiB", (Path(directory) / "server.env").read_text())
        for invalid in ({"database_buffer_pool_size": "1g"},
                        {"database_buffer_pool_size": "1g", "database_memory_limit": "1g"},
                        {"database_buffer_pool_size": "invalid", "database_memory_limit": "3g"}):
            with self.assertRaises(ValueError):
                manage.performance_resource_config(invalid)

    def test_guild_solo_creation_requires_explicit_boolean(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            for value in [None, False, True]:
                config = {"host_ip": "192.168.1.50", "server_ip": "10.253.90.2", "database_ip": "10.253.90.3", "subnet": "10.253.90.0/24", "database_password": "abc", "root_password": "def", "admin_token": "abc", "body_codec": "plaintext", "client_body_codec": "plaintext", "joust_event_enabled": True}
                if value is not None:
                    config["guild_solo_create"] = value
                manage.generate(config, {"ports": [10006]})
                self.assertIn("DNFBRIDGE_GUILD_SOLO_CREATE=" + str(value is True).lower(), (Path(directory) / "server.env").read_text())
            for value in ["false", "true", 0, 1]:
                with self.assertRaises(ValueError):
                    manage.generate({"host_ip": "192.168.1.50", "server_ip": "10.253.90.2", "database_ip": "10.253.90.3", "subnet": "10.253.90.0/24", "database_password": "abc", "root_password": "def", "admin_token": "abc", "body_codec": "plaintext", "client_body_codec": "plaintext", "joust_event_enabled": True} | {"guild_solo_create": value}, {"ports": [10006]})

    def test_advertised_region_rejects_invalid_values_before_writing(self):
        for value in (-1, 250, True, "1", 1.5):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory:
                with patch.object(manage, "RUNTIME", Path(directory)), self.assertRaisesRegex(ValueError, "channel_advertise_server"):
                    manage.generate({"channel_advertise_server": value}, {})
                self.assertEqual(list(Path(directory).iterdir()), [])

    def test_guild_ranking_requires_explicit_boolean(self):
        for value in (False, True):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                manage.generate(self.gm_config() | {"guild_ranking_enabled": value}, {"ports": [10006]})
                self.assertIn("DNFBRIDGE_GUILD_RANKING_ENABLED=" + str(value).lower(), (Path(directory) / "server.env").read_text())
        for value in (None, "true", "false", 0, 1):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                with self.assertRaisesRegex(ValueError, "guild_ranking_enabled"):
                    manage.generate({"guild_ranking_enabled": value}, {})
                self.assertEqual(list(Path(directory).iterdir()), [])
    def test_guardian_policy_is_explicit_and_preserves_false(self):
        policy = {"first_purchase": "free_once", "initial_level": 1, "initial_skills": [1]*5, "first_select": False}
        for config in (self.gm_config(), self.gm_config() | {"guild_essence_enabled": True, "guild_guardian_policy": policy}):
            with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                manage.generate(config, {"ports": [10006]})
                env = dict(line.split("=",1) for line in (Path(directory)/"server.env").read_text().splitlines())
                self.assertEqual(env["DNFBRIDGE_GUILD_ESSENCE_ENABLED"], str(config.get("guild_essence_enabled",False)).lower())
                raw = env["DNFBRIDGE_GUILD_GUARDIAN_POLICY"]
                self.assertEqual(json.loads(raw) if raw else None, config.get("guild_guardian_policy"))
        bad = [None, {}, "{}", policy | {"first_purchase":"unknown"}, policy | {"initial_level":True}, policy | {"initial_level":0}, policy | {"initial_skills":[6]*5}, policy | {"initial_skills":[1]*4}, policy | {"first_select":1}, policy | {"extra":True}]
        for value in bad:
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory, patch.object(manage,"RUNTIME",Path(directory)):
                with self.assertRaisesRegex(ValueError,"guild_guardian_policy"):
                    manage.generate({"guild_guardian_policy":value},{})
                self.assertEqual(list(Path(directory).iterdir()),[])
        for value in (None,0,1,"true"):
            with self.subTest(enabled=value), tempfile.TemporaryDirectory() as directory, patch.object(manage,"RUNTIME",Path(directory)):
                with self.assertRaisesRegex(ValueError,"guild_essence_enabled"):
                    manage.generate({"guild_essence_enabled":value},{})
                self.assertEqual(list(Path(directory).iterdir()),[])

    def gm_config(self):
        return {"host_ip":"192.168.1.50", "server_ip":"10.254.90.2", "database_ip":"10.254.90.3", "subnet":"10.254.90.0/24", "database_password":"abc", "root_password":"def", "admin_token":"ab"*24, "body_codec":"plaintext", "client_body_codec":"plaintext", "joust_event_enabled":True}

    def test_guild_contribution_policy_explicit_mapping(self):
        for policy in ("", "daily-v1"):
            with self.subTest(policy=policy), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                manage.generate(self.gm_config() | {"guild_contribution_policy": policy}, {"ports": [10006]})
                self.assertIn("DNFBRIDGE_GUILD_CONTRIBUTION_POLICY=" + policy + "\n", (Path(directory) / "server.env").read_text())
        for value in (None, True, 1, [], "unknown", "daily-v1\nINJECT=value"):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                with self.assertRaisesRegex(ValueError, "guild_contribution_policy"):
                    manage.generate({"guild_contribution_policy": value}, {})
                self.assertEqual(list(Path(directory).iterdir()), [])

    def test_guild_hongbao_explicit_mapping(self):
        for value in (False, True):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                manage.generate(self.gm_config() | {"guild_hongbao_enabled": value}, {"ports": [10006]})
                self.assertIn("DNFBRIDGE_GUILD_HONGBAO_ENABLED=" + str(value).lower() + "\n", (Path(directory) / "server.env").read_text())
        for value in (None, 1, "true", []):
            with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                with self.assertRaisesRegex(ValueError, "guild_hongbao_enabled"):
                    manage.generate({"guild_hongbao_enabled": value}, {})
                self.assertEqual(list(Path(directory).iterdir()), [])

    def test_gm_is_disabled_by_default(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            manage.generate(self.gm_config(), {"ports": [10006]})
            self.assertNotIn("DNFBRIDGE_GM_", (Path(directory) / "server.env").read_text())
            spec = json.loads((Path(directory) / "compose.json").read_text())
            self.assertFalse(any(":18112:" in p for p in spec["services"]["server"]["ports"]))

    def test_legacy_gm_requires_migration_before_any_write(self):
        for enabled in (True, "true", None):
            with self.subTest(enabled=enabled), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                original = Path(directory) / "compose.json"
                original.write_text('{"services":{"gm":{"image":"keep-running"}}}')
                before = original.read_bytes()
                with self.assertRaisesRegex(ValueError, "GM moved"):
                    manage.generate(self.gm_config() | {"gm_enabled": enabled}, {"ports": [10006]})
                self.assertEqual(original.read_bytes(), before)
                self.assertEqual([p.name for p in Path(directory).iterdir()], ["compose.json"])

    def test_private_game_api_remains_without_gm(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            secret = "ab" * 24
            manage.generate(self.gm_config() | {"player_admin_secret": secret}, {"ports": [10006]})
            spec = json.loads((Path(directory) / "compose.json").read_text())
            self.assertEqual(set(spec["services"]), {"server", "db"})
            self.assertNotIn(secret, json.dumps(spec))
            self.assertIn("DNFBRIDGE_PLAYER_ADMIN_SECRET=" + secret, (Path(directory) / "server.env").read_text())
            self.assertFalse((Path(directory) / "gm").exists())
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            with self.assertRaises(ValueError):
                manage.generate(self.gm_config() | {"player_admin_secret": "invalid"}, {"ports": [10006]})
            self.assertEqual(list(Path(directory).iterdir()), [])

    def test_prepare_refuses_legacy_gm_before_assets_or_docker(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)), patch.object(manage, "run") as run:
            instance = Path(directory) / "instance.json"
            instance.write_text(json.dumps(self.gm_config() | {"gm_enabled": True}))
            original = instance.read_bytes()
            with self.assertRaisesRegex(ValueError, "GM moved"):
                manage.prepare(Namespace(host_ip=None, client_dir=None))
            self.assertEqual(instance.read_bytes(), original)
            self.assertEqual([p.name for p in Path(directory).iterdir()], ["instance.json"])
            run.assert_not_called()

    def test_only_lan_addresses_are_accepted(self):
        for value in ("0.0.0.0", "127.0.0.1", "8.8.8.8", "169.254.1.1", "::1"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                manage.private_ipv4(value)
        self.assertEqual(manage.private_ipv4("192.168.1.50"), "192.168.1.50")

    def test_secrets_and_database_are_not_published(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            config = {"host_ip": "192.168.1.50", "server_ip": "10.253.90.2", "database_ip": "10.253.90.3",
                      "subnet": "10.253.90.0/24", "database_password": "DB_PRIVATE", "root_password": "ROOT_PRIVATE",
                      "admin_token": "ADMIN_PRIVATE", "body_codec": "plaintext", "client_body_codec": "plaintext",
                      "joust_event_enabled": True}
            manage.generate(config, {"ports": [10011, 10019]})
            text = (Path(directory) / "compose.json").read_text()
            spec = json.loads(text)
            self.assertNotIn("PRIVATE", text)
            self.assertNotIn("ports", spec["services"]["db"])
            ports = spec["services"]["server"]["ports"]
            self.assertEqual(ports[:3], [f"127.0.0.1:{p}:{p}/tcp" for p in (7001, 17002, 18111)])
            self.assertEqual(ports[3:5], ["192.168.1.50:10011:10011/tcp", "192.168.1.50:10019:10019/tcp"])
            for port in ports:
                self.assertFalse(ipaddress.ip_address(port.split(":")[0]).is_unspecified)
            self.assertIn("DNFBRIDGE_PARTY_UDP_RELAY_MODE=embedded", (Path(directory) / "server.env").read_text())
            self.assertIn("DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=0\n", (Path(directory) / "server.env").read_text())
            config["channel_advertise_server"] = 1
            manage.generate(config, {"ports": [10011, 10019]})
            self.assertIn("DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=1\n", (Path(directory) / "server.env").read_text())
            self.assertEqual(spec["volumes"], {"database": {}})

    def test_overlapping_network_fails_before_deployment(self):
        config = {"subnet": "10.253.90.0/24", "server_ip": "10.253.90.2", "database_ip": "10.253.90.3"}
        other = [{"Name": "other-project", "IPAM": {"Config": [{"Subnet": "10.253.0.0/16"}]}}]
        with patch.object(manage, "run", side_effect=["abc\n", json.dumps(other)]), self.assertRaisesRegex(ValueError, "overlaps"):
            manage.check_network(config)

    def test_remote_profile_keeps_database_private_and_survives_container_exit(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            config = {"host_ip": "10.90.0.1", "server_ip": "10.254.90.2", "database_ip": "10.254.90.3",
                      "subnet": "10.254.90.0/24", "database_password": "abc", "root_password": "def",
                      "admin_token": "123", "body_codec": "plaintext", "client_body_codec": "plaintext",
                      "joust_event_enabled": True, "go_memory_limit": "2500MiB", "server_memory_limit": "3g",
                      "database_memory_limit": "384m", "restart": "unless-stopped"}
            manage.generate(config, {"ports": [10006, 10508]})
            services = json.loads((Path(directory) / "compose.json").read_text())["services"]
            self.assertNotIn("ports", services["db"])
            self.assertEqual(services["db"]["mem_limit"], "384m")
            self.assertEqual(services["server"]["mem_limit"], "3g")
            self.assertEqual(services["server"]["restart"], "unless-stopped")
            self.assertEqual(services["server"]["ports"][3], "10.90.0.1:10006:10006/tcp")
            self.assertIn("GOMEMLIMIT=2500MiB", (Path(directory) / "server.env").read_text())

    def test_runtime_compatibility_accepts_upgrade_room_pvf_image_queue_and_fame_rules(self):
        valid = {
            "DNFBRIDGE_UPGRADE_ROOM_REPLY": "reference_drop",
            "DNFBRIDGE_PVF_IMAGE": "off",
            "DNFBRIDGE_EVENT_QUEUE_SIZE": "1024",
            "DNFBRIDGE_FAME_RULES_PATH": "/runtime/configs/custom_fame_rules.json",
        }
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            manage.generate(self.gm_config() | {"runtime_compatibility": valid}, {"ports": [10006]})
            env = dict(line.split("=", 1) for line in (Path(directory) / "server.env").read_text().splitlines())
            for key, value in valid.items():
                self.assertEqual(env.get(key), value)
        invalid_cases = [
            {"DNFBRIDGE_UPGRADE_ROOM_REPLY": "invalid"},
            {"DNFBRIDGE_PVF_IMAGE": "maybe"},
            {"DNFBRIDGE_EVENT_QUEUE_SIZE": "16"},
            {"DNFBRIDGE_EVENT_QUEUE_SIZE": "4096"},
            {"DNFBRIDGE_EVENT_QUEUE_SIZE": "abc"},
            {"DNFBRIDGE_FAME_RULES_PATH": "/etc/passwd"},
            {"DNFBRIDGE_FAME_RULES_PATH": "/runtime/../etc/fame.json"},
            {"DNFBRIDGE_FAME_RULES_PATH": "/runtime/configs/fame.json\nINJECT=1"},
        ]
        for bad in invalid_cases:
            with self.subTest(bad=bad), tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
                with self.assertRaises(ValueError):
                    manage.generate(self.gm_config() | {"runtime_compatibility": bad}, {"ports": [10006]})
                self.assertEqual(list(Path(directory).iterdir()), [])

    def _fake_channel_report(self):
        import re
        raw_channel = manage.CHANNEL_TABLE.read_bytes()
        ports = [10000 + int(v) for v in re.findall(rb"(?m)^[ \t]*(\d+)[ \t]+`<chn_channel_info_[^`]+>`", raw_channel)]
        return json.dumps({
            "sha256": manage.CHANNEL_TABLE_SHA256,
            "source": "external:channel.override.etc",
            "channels": 120,
            "ports": ports,
        })

    def _make_pvf_image_bytes(self, pvf_bytes):
        import hashlib, struct
        hdr = bytearray(64)
        hdr[0:8] = b"PVFIMG01"
        struct.pack_into("<I", hdr, 8, 1)
        struct.pack_into("<Q", hdr, 24, len(pvf_bytes))
        hdr[32:64] = hashlib.sha256(pvf_bytes).digest()
        return bytes(hdr) + b"PAYLOAD"

    def test_prepare_copies_sibling_pvf_image_and_cleans_stale_image(self):
        fake_report = self._fake_channel_report()
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            src_dir = root / "src"
            src_dir.mkdir()
            pvf_v1 = b"PVF-TEST-V1"
            src_pvf = src_dir / "Script.pvf"
            src_img = src_dir / "Script.pvf.img"
            src_pvf.write_bytes(pvf_v1)
            img_v1 = self._make_pvf_image_bytes(pvf_v1)
            src_img.write_bytes(img_v1)
            runtime = root / "runtime"
            args = Namespace(
                host_ip="192.168.1.50",
                client_dir=None,
                pvf=str(src_pvf),
                channel_info=None,
                public_host=None,
                apply_recommended=False,
                buff_group_sync=None,
                black_diamond_secret_shop=None,
            )
            with patch.object(manage, "RUNTIME", runtime), \
                 patch.object(manage, "check_network"), \
                 patch.object(manage, "run", return_value=fake_report), \
                 patch("socket.socket"):
                manage.prepare(args)
            copied_img = runtime / "data" / "Script.pvf.img"
            self.assertTrue(copied_img.is_file())
            self.assertEqual(copied_img.read_bytes(), img_v1)
            manifest = json.loads((runtime / "data" / "manifest.json").read_text())
            self.assertEqual(manifest["pvf_image_sha256"], manage.digest(src_img))
            env = (runtime / "server.env").read_text()
            self.assertIn("DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX=1\n", env)

            # Replacing Script.pvf without a new sibling .img removes stale Script.pvf.img.
            (runtime / "data" / "Script.pvf").unlink()
            src_img.unlink()
            src_pvf.write_bytes(b"PVF-TEST-V2-LONGER")
            with patch.object(manage, "RUNTIME", runtime), \
                 patch.object(manage, "check_network"), \
                 patch.object(manage, "run", return_value=fake_report), \
                 patch("socket.socket"):
                manage.prepare(args)
            self.assertFalse(copied_img.exists())
            manifest2 = json.loads((runtime / "data" / "manifest.json").read_text())
            self.assertNotIn("pvf_image_sha256", manifest2)

    def test_v219_pack_a_and_pack_b_cross_pairing_is_rejected(self):
        pack_a_pvf = "7ae3ce7cdd178152322d3c40e3518a907c82b33b17d413d302b0e40ec875dcd5"
        pack_b_pvf = "ac205ae191ab99f6fd6ad96d3093e948df0cde769197c22521b5fcc4066e8f18"
        for pack_a_exe, pack_b_exe in (
            ("1cfb21eb2e26f5ef2d4b684113580b4de05ac7299aba2b4c5e320ef9e7909493",
             "ae61fffd92fae795f29f28c2869c66b293592fe9f59eb7698321737dbda7f304"),  # V219
            ("26026e2baf73523c328deb65b117324892d322ee3ae0d5dd35486fe7c9fd9897",
             "b8175d322d32afea8544b10e52dd2fde1a275ffea73494b4b1eaf66b1af7ad00"),  # V220
        ):
            self.assertEqual(manage.BUFF_GROUP_CLIENTS.get(pack_a_exe), "on")
            self.assertEqual(manage.BUFF_GROUP_CLIENTS.get(pack_b_exe), "on")
            self.assertIn(pack_a_exe, manage.TAG_BUFF_CLIENTS)
            self.assertIn(pack_b_exe, manage.BLACK_DIAMOND_SECRET_SHOP_CLIENTS)
            manage.check_v219_pack_pairing(pack_a_exe, pack_a_pvf)
            manage.check_v219_pack_pairing(pack_b_exe, pack_b_pvf)
            manage.check_v219_pack_pairing(pack_a_exe, "0" * 64)  # custom PVF allowed
            with self.assertRaisesRegex(ValueError, "cannot be mixed"):
                manage.check_v219_pack_pairing(pack_a_exe, pack_b_pvf)
            with self.assertRaisesRegex(ValueError, "cannot be mixed"):
                manage.check_v219_pack_pairing(pack_b_exe, pack_a_pvf)

    def test_existing_instance_channel_advertise_server_migration_rules(self):
        fake_report = self._fake_channel_report()
        cases = [
            ("missing_regular_prepare", {}, False, "0"),
            ("missing_apply_recommended", {}, True, "1"),
            ("explicit_zero_apply_recommended", {"channel_advertise_server": 0}, True, "0"),
            ("explicit_one_regular_prepare", {"channel_advertise_server": 1}, False, "1"),
        ]
        for name, extra, apply_rec, want in cases:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as directory:
                runtime = Path(directory) / "runtime"
                assets = runtime / "data"
                assets.mkdir(parents=True)
                (assets / "Script.pvf").write_bytes(b"PVF-EXISTING")
                (assets / "channel.override.etc").write_bytes(manage.CHANNEL_TABLE.read_bytes())
                base = self.gm_config() | {
                    "database_password": "ab" * 24,
                    "root_password": "cd" * 24,
                    "admin_token": "ef" * 32,
                    "channel_file": "channel.override.etc",
                    "buff_group_sync": "on",
                    "client_version": "official-24.9",
                } | extra
                (runtime / "instance.json").write_text(json.dumps(base), encoding="utf-8")
                args = Namespace(
                    host_ip=None,
                    client_dir=None,
                    pvf=None,
                    channel_info=None,
                    public_host=None,
                    apply_recommended=apply_rec,
                    buff_group_sync=None,
                    black_diamond_secret_shop=None,
                )
                with patch.object(manage, "RUNTIME", runtime), \
                     patch.object(manage, "check_network"), \
                     patch.object(manage, "run", return_value=fake_report), \
                     patch("socket.socket"):
                    manage.prepare(args)
                env = (runtime / "server.env").read_text(encoding="utf-8")
                self.assertIn(f"DNFBRIDGE_CHANNEL_ADVERTISE_SERVER_INDEX={want}\n", env)

    def test_go_gc_validation_and_env_render(self):
        with tempfile.TemporaryDirectory() as directory, patch.object(manage, "RUNTIME", Path(directory)):
            manage.generate(self.gm_config() | {"go_gc": 40}, {"ports": [10006]})
            env_with_gc = (Path(directory) / "server.env").read_text(encoding="utf-8")
            self.assertIn("GOGC=40\n", env_with_gc)
            manage.generate(self.gm_config(), {"ports": [10006]})
            env_default = (Path(directory) / "server.env").read_text(encoding="utf-8")
            self.assertNotIn("GOGC=", env_default)
            for bad in (9, 1001, True, "40", None):
                with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, "go_gc"):
                    manage.generate(self.gm_config() | {"go_gc": bad}, {"ports": [10006]})


if __name__ == "__main__":
    unittest.main()
