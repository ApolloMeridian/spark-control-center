import type { ApplicationFilters, SparkApplication } from "./types";
export function overviewLink(key: string, namespace?: string, range?: { from: string; to: string }) {
  const params = new URLSearchParams();
  if (namespace) params.set("namespace", namespace);
  if (key.startsWith("HISTORY") && range) {
    params.set("scope", key === "HISTORY" ? "submitted" : "failed");
    params.set("from", range.from);
    params.set("to", range.to);
  } else {
    params.set("scope", "live");
    params.set(
      "state",
      key === "FAILED" ? "FAILED,SUBMISSION_FAILED" : key === "PENDING" ? "PENDING,SUBMITTED" : key,
    );
  }
  return "/applications?" + params.toString();
}
export function matchesScope(app: SparkApplication, f: ApplicationFilters) {
  if (f.state && !f.state.split(",").includes(app.state)) return false;
  if (f.scope === "live") return !app.historical;
  if (f.scope !== "failed" && f.scope !== "submitted") return true;
  if (f.scope === "failed" && !["FAILED", "SUBMISSION_FAILED"].includes(app.state)) return false;
  const time = Date.parse(
    (f.scope === "failed" ? app.finishedAt || app.lastObservedAt : app.createdAt) || "",
  );
  return time >= Date.parse(f.from || "") && time <= Date.parse(f.to || "");
}
