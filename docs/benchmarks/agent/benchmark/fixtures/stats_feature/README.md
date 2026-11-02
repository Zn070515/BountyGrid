# Stats feature fixture

The stats package has four layers: `core.py` (mean/median/stdev),
`window.py` (rolling windows), `report.py` (the summary used by the CLI), and
`api.py` (the public facade exercised by the hidden probe).

`core.stdev` is a stub and `window.rolling_mean` drops the final full window.
Implement population standard deviation and full-window rolling means; keep
the public API and tests unchanged. The hidden probe calls the facade, so the
summary must use the same implementations.
