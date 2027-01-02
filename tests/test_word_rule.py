"""The separator list of the word rule aavanam/text/v2 (CRD-TXT-11, CRD-TXT-12)."""
import sys
import unicodedata
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'src'))

from aavanam.separators import RANGES, SEQUENCES, blanked  # noqa: E402

CATEGORIES = {'Pc', 'Pd', 'Ps', 'Pe', 'Pi', 'Pf', 'Po', 'Sm', 'Sc', 'Sk', 'So', 'Zs', 'Zl', 'Zp', 'Cc', 'Cf'}


class WordRuleTest(unittest.TestCase):
    def test_the_list_is_the_list_of_the_document(self):
        text = (ROOT / 'docs/contracts/20-content-reads-and-text-search.md').read_text('utf-8')
        block = text.split('**CRD-TXT-12.**')[1].split('```text\n')[1].split('```')[0]
        self.assertEqual(RANGES.strip(), block.strip())
        ends = [[int(x, 16) for x in part.split('-')] for part in RANGES.split()]
        self.assertTrue(all(a[-1] + 1 < b[0] for a, b in zip(ends, ends[1:])))
        self.assertIn(f'these {len(ends)} ranges', text)

    def test_the_list_agrees_with_the_categories_of_this_python(self):
        """A Python version has one Unicode version. A code point that this version assigns keeps its category in most
        cases, so the test uses the version of the list only."""
        if unicodedata.unidata_version != '17.0.0':
            self.skipTest(f'this Python has Unicode {unicodedata.unidata_version}')
        want = {chr(n).encode() for n in range(0x80, 0x110000) if unicodedata.category(chr(n)) in CATEGORIES}
        self.assertEqual(SEQUENCES, want)

    def test_only_a_complete_sequence_is_a_separator(self):
        for data, want in ((b'a\xe2\x80\x94b', b'a   b'), (b'a\xe2\x80 b', b'a\xe2\x80 b'), (b'\xe2\xe2\x80\x94', b'\xe2   '),
                           (b'\xc2\xa7\xa7', b'  \xa7'), (b'\xc0\xa7', b'\xc0\xa7'), ('é漢'.encode(), 'é漢'.encode())):
            self.assertEqual(blanked(data), want)


if __name__ == '__main__':
    unittest.main()
