# Grouping domain API contract

The hidden Vitest suite imports from `src/index.ts`. Export these names:

- `createGroupingDefinition(groupCount?: number): CapabilityDefinition`
- `createEmptyGroupingDefinition(): CapabilityDefinition`
- `compileGroupingDefinition(definition: CapabilityDefinition): CapabilityCompileResult`
- `groupingCompiler: CapabilityCompiler`
- `groupingCapability: CapabilityRegistration`
- `normalizeGroupingGroups(specs, allowedParticipantIds, options): readonly NormalizedGroupingGroup[]`
- types `GroupingDefinition`, `CompiledGroupingArtifact`, `GroupingGroupSpec`,
  `NormalizedGroupingGroup`.

## Definition and compiler

- `GroupingDefinition` is `{ schemaVersion: 1, groupCount?: number }`.
- `createGroupingDefinition()` returns `{schemaVersion: 1, payload: {schemaVersion: 1}}`;
  with a count it also carries `groupCount`.
- Compilation rejects a non-object payload with `PAYLOAD_INVALID`, a schema version
  other than 1 with `SCHEMA_VERSION`, and a `groupCount` that is not a positive
  integer with `GROUP_COUNT_INVALID`.
- A successful compile returns a deep-frozen plan with `capabilityKey: "grouping"`,
  the freezable artifact and `contentHash: capabilityDefinitionHash(definition)`.

## Manifest

`groupingCapability.manifest` must contain:

- `identity: "grouping"`, `version: "1"`, `definitionSchemaVersion: 1`
- `dependencies: ["registration", "competition"]`, `conflicts: []`
- `surfaces: ["ops"]`, `permissions: ["grouping.manage"]`, `scopes: []`
- `commands` including `"grouping.stage.freeze"` (the full list is in SPEC.md)
- `queries: ["grouping.describe"]` and the grouping events from SPEC.md.

## Partition rules (`normalizeGroupingGroups`)

- `specs` must be non-empty; each group needs at least one participant.
- A blank name defaults to `第 N 组` (1-based); duplicate names fail.
- Participant ids are trimmed; an id outside `allowedParticipantIds` fails with
  `GROUPING_SOURCE_UNKNOWN`; the same participant in two groups fails.
- `complete: true` requires every source participant exactly once; a short or
  oversized partition fails with `GROUPING_INCOMPLETE` and a message that names
  the missing participants.
- When `options.groupCount` is provided, the group count must match exactly and
  the error message must say `needs exactly N groups`.
- Return a deep-frozen array of `{name, participantIds}` in input order.

Error messages are part of the contract for the phrases above (`duplicated`,
`not in the source roster`, `cannot belong to two groups`, `missing participants`,
`needs exactly N groups`).
