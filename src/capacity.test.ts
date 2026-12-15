import { expect, it } from "vitest";
import {
  efficiency,
  pressure,
  recommend,
  capacityCSV,
  loadCapacity,
  csvCell,
  type Group,
} from "./capacity";
const g: Group = {
  uid: "test",
  namespace: "spark",
  application: "app",
  owner: "test",
  image: "x",
  workflow: "",
  role: "executor",
  samples: 20,
  complete: 20,
  instances: 10,
  minInstances: 10,
  request: { cpu: 20, memoryGiB: 80 },
  used: { cpu: 4, memoryGiB: 40 },
  peak: { cpu: 8, memoryGiB: 48 },
  podPeak: { cpu: 1, memoryGiB: 6 },
  podRequest: { cpu: 2, memoryGiB: 8 },
};
it("sizes fixed executors using both peak resources and headroom", () => {
  expect(efficiency(g, "cpu")).toBe(0.2);
  expect(recommend(g)).toEqual({ cpu: 1.5, memoryGiB: 8, instances: 8 });
  expect(recommend({ ...g, minInstances: 1 })?.instances).toBeUndefined();
});
it("withholds efficiency or sizing on incomplete or too few observations", () => {
  expect(efficiency({ ...g, complete: 3 }, "cpu")).toBeNull();
  expect(recommend({ ...g, complete: 3 })).toBeUndefined();
  expect(recommend({ ...g, complete: 14, samples: 14 })).toBeUndefined();
  expect(pressure({ at: "", pool: "elastic", requested: g.request })).toBeNull();
  expect(
    pressure({ at: "", pool: "fixed", requested: g.request, capacity: g.request, remaining: g.used }),
  ).toBe(0.8);
});
it("exports only filtered roles and escapes spreadsheet formulas", async () => {
  const d = await loadCapacity(
    new URLSearchParams({ owner: "ml-user", from: "2026-01-01", to: "2026-01-02" }),
    new AbortController().signal,
  );
  expect(d.groups).toHaveLength(2);
  const text = capacityCSV(d);
  expect(text).toContain("ml-user");
  expect(text).not.toContain("demo-user");
  expect(csvCell(" =1+2")).toBe(`"' =1+2"`);
  expect(csvCell('a"b')).toBe('"a""b"');
});
