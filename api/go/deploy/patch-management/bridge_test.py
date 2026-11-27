import unittest
from bridge import patch_manual_action

class BridgeTests(unittest.TestCase):
    def test_only_manual_patch_action_changes(self):
        source='const _n="/winupdate";async function mo(t){const{data:e}=await j.post(`${_n}/${t}/install/`);return e}const other="unchanged";"Install Approved Updates";"Install Patches Now";'
        result=patch_manual_action(source)
        self.assertIn('window.location.assign("/patch-management/"+encodeURIComponent(t))',result)
        self.assertIn('const other="unchanged"',result)
        self.assertNotIn('/install/',result)
        self.assertIn('Transaktionsvorschau öffnen',result)
    def test_unknown_or_ambiguous_bundle_is_rejected(self):
        for source in ['', 'const _n="/software";async function mo(t){const{data:e}=await j.post(`${_n}/${t}/install/`);return e}"Install Approved Updates";"Install Patches Now";']:
            with self.assertRaises(ValueError): patch_manual_action(source)

if __name__=='__main__': unittest.main()
