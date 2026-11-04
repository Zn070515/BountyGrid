# Publishing vote-result API contract

The hidden Vitest suite imports from `src/index.ts`. Implement in
`src/capabilities/publishing.ts` and export through the existing index.

## Types

```ts
interface VoteResultEntry {
  contestantId: string;
  count: number;
  share: string;   // e.g. "50.00"
  ordinal: number; // display-order tie-breaker
}

interface ResultDecision {
  rank: number;
  contestantId: string;
  score: string;
  unit?: "score" | "percent";
}
```

## `buildVoteResultDecisions(entries)`

- Reject an empty list or an entry with a blank `contestantId`, a negative or
  non-integer `count`, a negative or non-integer `ordinal`, or an empty
  `share`; throw `fail("INVALID_INPUT", ...)`.
- Sort by `count` descending, then `ordinal` ascending.
- Ties share a rank: counts 10, 10, 5 produce ranks 1, 1, 3.
- Return deeply frozen decisions `{rank, contestantId: trimmed, score: share,
  unit: "percent"}` in the sorted order.

## Publishing composition

- `publishingCompiler.validateComposition({enabledCapabilities})` returns `[]`
  when `competition` or `voting` is enabled; otherwise it returns an issue with
  code `RESULT_SOURCE_REQUIRED` and path `"dependencies"`.
- `publishingCapability.manifest.dependencies` becomes `[]` (publishing is
  decoupled from competition).
- Add the `publishing.vote_result.confirm` command and the
  `publishing.vote_result.preview` query to the manifest. Keep all existing
  commands, queries, events and permissions.
