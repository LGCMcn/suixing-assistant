"""Run from any directory with Python 3.10+. No device, packages or network."""

import json
import plistlib
import struct
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path

MOBILE = Path(__file__).resolve().parents[2] / "mobile"
ANDROID = MOBILE / "android/app/src"
IOS = MOBILE / "ios"
A = "{http://schemas.android.com/apk/res/android}"


class PlatformChecks(unittest.TestCase):
    def test_manifest_and_backups(self):
        manifest = ET.parse(ANDROID / "main/AndroidManifest.xml")
        permissions = {node.get(A + "name") for node in manifest.findall("uses-permission")}
        self.assertIn("android.permission.INTERNET", permissions)
        app = manifest.find("application")
        self.assertEqual(app.get(A + "allowBackup"), "false")
        self.assertEqual(app.get(A + "fullBackupContent"), "false")
        self.assertEqual(app.get(A + "dataExtractionRules"), "@xml/data_extraction_rules")
        rules = ET.parse(ANDROID / "main/res/xml/data_extraction_rules.xml")
        for mode in ("cloud-backup", "device-transfer"):
            self.assertIsNotNone(rules.find(f"{mode}/exclude[@domain='sharedpref'][@path='.']"))

    def test_only_debug_can_send_cleartext_to_loopback(self):
        app = ET.parse(ANDROID / "main/AndroidManifest.xml").find("application")
        self.assertEqual(app.get(A + "networkSecurityConfig"), "@xml/network_security_config")
        for variant in ("main", "debug"):
            config = ET.parse(ANDROID / variant / "res/xml/network_security_config.xml")
            self.assertEqual(config.find("base-config").get("cleartextTrafficPermitted"), "false")
            grants = config.findall(".//*[@cleartextTrafficPermitted='true']")
            self.assertEqual(len(grants), int(variant == "debug"))
            for grant in grants:
                self.assertEqual(grant.tag, "domain-config")
                self.assertEqual([n.text for n in grant], ["127.0.0.1"])
                self.assertEqual(grant.find("domain").get("includeSubdomains"), "false")

    def test_ios_has_no_transport_exceptions_or_shared_keychain(self):
        info = plistlib.loads((IOS / "Runner/Info.plist").read_bytes())
        self.assertNotIn("NSAppTransportSecurity", info)
        self.assertEqual(info["CFBundleDisplayName"], "随行助手")
        project = (IOS / "Runner.xcodeproj/project.pbxproj").read_text(encoding="utf-8")
        self.assertEqual(project.count("CODE_SIGN_ENTITLEMENTS = Runner/Runner.entitlements;"), 3)
        entitlements = plistlib.loads((IOS / "Runner/Runner.entitlements").read_bytes())
        self.assertEqual(entitlements["keychain-access-groups"], [])

    def test_bundled_ios_icons_are_sized_and_opaque(self):
        catalog = IOS / "Runner/Assets.xcassets/AppIcon.appiconset"
        images = json.loads((catalog / "Contents.json").read_text(encoding="utf-8"))["images"]
        self.assertTrue(images)
        for entry in images:
            data = (catalog / entry["filename"]).read_bytes()
            expected = int(float(entry["size"].split("x")[0]) * int(entry.get("scale", "1x")[0]))
            self.assertEqual(data[:8], b"\x89PNG\r\n\x1a\n")
            self.assertEqual(struct.unpack(">II", data[16:24]), (expected, expected))
            self.assertEqual(data[25], 2, "use RGB without an alpha channel")


if __name__ == "__main__":
    unittest.main(verbosity=2)
