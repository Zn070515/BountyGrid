import unittest

from stats.api import mean, median, rolling_mean, stdev, summary


class TestStats(unittest.TestCase):
    def test_mean_median(self):
        self.assertEqual(mean([1, 2, 3, 4]), 2.5)
        self.assertEqual(median([1, 2, 3, 4]), 2.5)

    def test_population_stdev(self):
        self.assertEqual(stdev([2, 4, 4, 4, 5, 5, 7, 9]), 2.0)

    def test_rolling_mean_full_windows(self):
        self.assertEqual(rolling_mean([1, 2, 3, 4], 2), [1.5, 2.5, 3.5])

    def test_summary_uses_stdev(self):
        self.assertEqual(summary([2, 4, 4, 4, 5, 5, 7, 9])["stdev"], 2.0)


if __name__ == "__main__":
    unittest.main()
