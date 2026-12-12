import unittest

from package_release import without_defaults


class ManifestComparisonTests(unittest.TestCase):
    def test_protobuf_names_and_default_omission(self):
        source = {'plugin_id': 'example', 'global_config_schema': [
            {'json_schema': '{"additional_properties":false}', 'required': False}
        ]}
        runtime = {'pluginId': 'example', 'globalConfigSchema': [
            {'jsonSchema': '{"additional_properties":false}'}
        ]}
        self.assertEqual(without_defaults(source), without_defaults(runtime))

    def test_identity_schema_and_order_differences_remain_visible(self):
        source = {'plugin_id': 'original', 'supported_platforms': ['linux', 'darwin'],
                  'json_schema': '{"required":true}'}
        for changed in (
            dict(source, plugin_id='different'),
            dict(source, supported_platforms=['darwin', 'linux']),
            dict(source, json_schema='{"required":false}'),
        ):
            self.assertNotEqual(without_defaults(source), without_defaults(changed))


if __name__ == '__main__':
    unittest.main()
