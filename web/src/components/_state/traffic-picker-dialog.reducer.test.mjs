import { createTrafficPickerState, trafficPickerReducer } from "./traffic-picker-dialog.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const reduce = (actions, state = createTrafficPickerState()) => actions.reduce(trafficPickerReducer, state);

test("a filter edit returns to the first page; selections survive paging", () => {
  const first = createTrafficPickerState().pagination.page;
  const s = reduce([
    { type: "selectionChanged", ids: ["a", "b"], checked: true },
    { type: "pagination/pageChanged", page: first + 2 },
    { type: "selectionChanged", ids: ["c"], checked: true },
    { type: "selectionChanged", ids: ["a"], checked: false },
  ]);
  assert.deepEqual([...s.selected].sort(), ["b", "c"]);
  assert.equal(reduce([{ type: "filtersChanged", patch: { host: "x" } }], s).pagination.page, first);
});

test("the task filter defaults to all and a change returns to the first page", () => {
  assert.equal(createTrafficPickerState().filters.taskId, "all");
  const s = reduce([
    { type: "pagination/pageChanged", page: 2 },
    { type: "selectionChanged", ids: ["a"], checked: true },
    { type: "filtersChanged", patch: { taskId: "12" } },
  ]);
  assert.equal(s.filters.taskId, "12");
  assert.equal(s.pagination.page, 0);
  assert.deepEqual([...s.selected], ["a"]);
});

test("starting a load clears the previous error", () => {
  const failed = reduce([{ type: "loadFailed", error: "offline" }]);
  assert.equal(reduce([{ type: "list/loadStarted" }], failed).error, "");
});
