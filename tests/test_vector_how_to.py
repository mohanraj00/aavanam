"""The how-to page of a vector search: its function, its example and its sizes. The script that runs a model does not run."""
from __future__ import annotations

import contextlib
import io
import re
import unittest

from support import ROOT

PAGE = (ROOT / 'docs/how-to/search-with-vectors.md').read_text(encoding='utf-8')
CONVERT, EMBED, EXAMPLE = re.findall(r'```python\n(.*?)```', PAGE, re.S)
EXPECTED = re.search(r'Output:\n\n```text\n(.*?)```', PAGE, re.S).group(1)


class VectorHowToTest(unittest.TestCase):
    def test_the_example_of_the_how_to_page_runs(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            exec(compile(EXAMPLE, 'search-with-vectors.md', 'exec'), {'__name__': 'how_to'})
        self.assertEqual(out.getvalue(), EXPECTED)

    def test_the_int8_rule(self):
        scope = {}
        exec(compile(CONVERT, 'search-with-vectors.md', 'exec'), scope)
        to_int8 = scope['to_int8']
        # (3, 4) has the length 5: 0.6 * 127 = 76.2 and 0.8 * 127 = 101.6.
        self.assertEqual(to_int8([3.0, 4.0]), [76, 102])
        self.assertEqual(to_int8([-3.0, 4.0]), [-76, 102])
        self.assertEqual(to_int8([0.0, -2.0]), [0, -127])
        self.assertEqual(to_int8([3.0, 4.0], scale=200), [120, 127])  # 160 is clipped
        with self.assertRaises(ZeroDivisionError):
            to_int8([0.0, 0.0])

    def test_the_model_script_has_valid_syntax(self):
        compile(EMBED, 'search-with-vectors.md', 'exec')

    def test_the_sizes_agree_with_the_vector_form(self):
        readme = (ROOT / 'README.md').read_text(encoding='utf-8')
        section = readme.split('## Size of a vector index\n')[1].split('\n## ')[0]
        rows = [[int(x.replace(' ', '')) for x in row] for row in
                re.findall(r'^\| ([\d ]+) \| ([\d ]+) \| ([\d ]+) \| ([\d ]+) \|$', section, re.M)]
        self.assertEqual([r[0] for r in rows], [384, 768, 1024, 1536])
        for dimensions, item, thousands, most in rows:  # IDX-VEC-2 and IDX-VEC-3
            self.assertEqual((item, thousands, most), (32 + dimensions, 10000 * (32 + dimensions), 67108864 // (32 + dimensions)))
        self.assertIn(f'one index can have {67108864 // (32 + 384):,} units'.replace(',', ' '), PAGE)


if __name__ == '__main__':
    unittest.main()
