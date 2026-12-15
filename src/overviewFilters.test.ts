import { expect, it } from "vitest";
import { overviewLink, matchesScope } from "./overviewFilters";
import { sparkService } from "./service";
import { seedApplications } from "./mockData";
it("keeps namespace and grouped live states aligned with the overview", async () => {
  const ns = "spark-prod";
  const summary = await sparkService.getSummary({ namespace: ns });
  for (const [key, extra] of [
    ["PENDING", "SUBMITTED"],
    ["FAILED", "SUBMISSION_FAILED"],
  ] as const) {
    const params = Object.fromEntries(new URL(overviewLink(key, ns), "http://localhost").searchParams);
    const apps = await sparkService.listApplications(params);
    expect(apps).toHaveLength((summary.byState[key] ?? 0) + (summary.byState[extra] ?? 0));
    expect(apps.every((a) => a.namespace === ns)).toBe(true);
    expect(matchesScope({ ...seedApplications[0], state: extra, historical: true }, params)).toBe(false);
  }
});
it("uses completion time for failed history including archived records", () => {
  const range = { from: "2026-11-01T00:00:00Z", to: "2026-11-02T00:00:00Z" };
  const app = {
    ...seedApplications[0],
    historical: true,
    state: "SUBMISSION_FAILED" as const,
    createdAt: "2026-10-10T00:00:00Z",
    finishedAt: range.to,
  };
  const match = (key: string) =>
    matchesScope(
      app,
      Object.fromEntries(new URL(overviewLink(key, "spark", range), "http://localhost").searchParams),
    );
  expect(match("HISTORY_FAILED")).toBe(true);
  expect(match("HISTORY")).toBe(false);
});
