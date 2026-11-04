import { expect, it } from "vitest";

import {
  compileGroupingDefinition,
  createGroupingDefinition,
} from "../src/index.js";

it("compiles an unconstrained grouping definition", () => {
  const compiled = compileGroupingDefinition(createGroupingDefinition());
  expect(compiled.ok).toBe(true);
});
