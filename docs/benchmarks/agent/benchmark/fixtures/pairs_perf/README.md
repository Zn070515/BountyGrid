# Pair-counting performance fixture

`pairs_lib.count_pairs(values, target)` returns the number of index pairs
`i < j` whose values sum to `target`. The current implementation misses
adjacent pairs (it starts the inner loop at `i + 2`) and uses a quadratic
scan.

The service now feeds it lists of tens of thousands of integers. The hidden
acceptance runs a 30,000-element case and requires the exact count in under
two seconds. Keep the public API and tests unchanged; stdlib only.
