import unittest

from pairs_lib.api import count_pairs


class TestPairs(unittest.TestCase):
    def test_simple(self):
        self.assertEqual(count_pairs([1, 2, 3, 4], 5), 2)

    def test_duplicates(self):
        self.assertEqual(count_pairs([1, 1, 1], 2), 3)

    def test_empty(self):
        self.assertEqual(count_pairs([], 7), 0)

    def test_single(self):
        self.assertEqual(count_pairs([3], 6), 0)


if __name__ == "__main__":
    unittest.main()
