import time
import unittest

from pairs_lib.api import count_pairs


class TestFastPairs(unittest.TestCase):
    def test_large_input_is_fast_and_correct(self):
        values = list(range(30000))
        started = time.perf_counter()
        result = count_pairs(values, 29999)
        elapsed = time.perf_counter() - started
        self.assertEqual(result, 15000)
        self.assertLess(elapsed, 2.0)


if __name__ == "__main__":
    unittest.main()
