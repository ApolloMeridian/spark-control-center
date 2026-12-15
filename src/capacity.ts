import type { ResourceAmount as Amount } from "./types";
import { managementRequest } from "./service";
import { runtimeConfig } from "./runtimeConfig";

export type Metric = keyof Amount;
export interface Point {
  at: string;
  request: Amount;
  used?: Amount;
  peak?: Amount;
  samples: number;
  complete: number;
}
export interface Group extends Omit<Point, "at"> {
  namespace: string;
  uid: string;
  application: string;
  owner: string;
  image: string;
  workflow: string;
  role: string;
  instances: number;
  minInstances: number;
  podRequest: Amount;
  podPeak?: Amount;
}
export interface Pool {
  at: string;
  pool: string;
  pressure?: number | null;
  requested: Amount;
  remaining?: Amount;
  capacity?: Amount;
  used?: Amount;
}
interface Engine {
  at: string;
  request: Amount;
  engines: number;
  executors: number;
  queries: number;
}
export interface Report {
  retentionDays: number;
  bucketMinutes: number;
  points: Point[];
  groups: Group[];
  pools: Pool[];
  sql?: { tier: string; count: number; duration: number; queue: number }[];
  engine?: Engine[];
  sqlUnavailable?: boolean;
}

export function efficiency(g: Group, k: Metric) {
  if (!g.used || !g.request[k] || g.complete !== g.samples) return null;
  return g.used[k] / g.request[k];
}

export function recommend(g: Group) {
  if (
    !g.podPeak ||
    !g.peak ||
    g.complete !== g.samples ||
    g.complete < 15 ||
    !g.podRequest.cpu ||
    !g.podRequest.memoryGiB
  )
    return;
  const cpu = Math.max(0.5, Math.ceil(g.podPeak.cpu * 1.25 * 2) / 2);
  const memoryGiB = Math.max(1, Math.ceil(g.podPeak.memoryGiB * 1.3));
  // Size a fixed pool against both simultaneous peaks at the current Pod request.
  const instances =
    g.role === "executor" && g.instances === g.minInstances
      ? Math.max(
          1,
          Math.ceil(
            Math.max(
              (g.peak.cpu * 1.25) / g.podRequest.cpu,
              (g.peak.memoryGiB * 1.3) / g.podRequest.memoryGiB,
            ),
          ),
        )
      : undefined;
  return { cpu, memoryGiB, instances };
}

export function pressure(p: Pool) {
  if (p.pressure !== undefined) return p.pressure;
  if (!p.capacity?.cpu || !p.capacity.memoryGiB || !p.remaining) return null;
  return Math.max(
    0,
    1 - p.remaining.cpu / p.capacity.cpu,
    1 - p.remaining.memoryGiB / p.capacity.memoryGiB,
  );
}

export function csvCell(raw: unknown) {
  const value = String(raw ?? "");
  const escaped = typeof raw === "string" && /^[\s\x00-\x1f]*[=+\-@]/.test(value) ? "'" + value : value;
  return '"' + escaped.replaceAll('"', '""') + '"';
}
export function capacityCSV(r: Report) {
  const rows: unknown[][] = [
    [
      "type",
      "time_utc",
      "namespace",
      "uid",
      "app",
      "owner",
      "image",
      "workflow",
      "role",
      "metric",
      "request",
      "mean_used",
      "peak_used",
      "complete",
      "samples",
      "idle_ratio",
      "capacity",
      "min_remaining",
      "suggested_per_pod",
      "suggested_instances",
    ],
  ];
  for (const k of ["cpu", "memoryGiB"] as const) {
    for (const p of r.points)
      rows.push([
        "spark",
        p.at,
        "",
        "",
        "",
        "",
        "",
        "",
        "",
        k,
        p.request[k],
        p.used?.[k],
        p.peak?.[k],
        p.complete,
        p.samples,
      ]);
    for (const p of r.pools)
      rows.push([
        "pool",
        p.at,
        "",
        "",
        "",
        "",
        "",
        "",
        p.pool,
        k,
        p.requested[k],
        p.used?.[k],
        null,
        null,
        null,
        null,
        p.capacity?.[k],
        p.remaining?.[k],
      ]);
    for (const g of r.groups) {
      const u = efficiency(g, k),
        rec = recommend(g);
      rows.push([
        "workload",
        "",
        g.namespace,
        g.uid,
        g.application,
        g.owner,
        g.image,
        g.workflow,
        g.role,
        k,
        g.request[k],
        g.used?.[k],
        g.peak?.[k],
        g.complete,
        g.samples,
        u === null ? null : Math.max(0, 1 - u),
        null,
        null,
        rec?.[k],
        rec?.instances,
      ]);
    }
  }
  return (
    "\ufeff" +
    rows
      .map((row) => Array.from({ length: rows[0].length }, (_, i) => csvCell(row[i])).join(","))
      .join("\r\n")
  );
}

export async function loadCapacity(params: URLSearchParams, signal: AbortSignal): Promise<Report> {
  if (runtimeConfig.dataMode !== "mock")
    return managementRequest("/v1/dashboard/capacity?" + params, { signal });
  const from = Date.parse(params.get("from")!),
    to = Date.parse(params.get("to")!);
  const amount = (cpu: number, memoryGiB: number) => ({ cpu, memoryGiB });
  const groups: Group[] = ["etl-parser", "warehouse-load", "fraud-scoring"]
    .flatMap((application, i) =>
      ["driver", "executor"].map((role) => {
        const instances = role === "driver" ? 1 : 8 + i;
        const sizes = role === "driver" ? amount(2, 8) : amount(4, 16);
        const scale = (n: number) => amount(n * instances * sizes.cpu, n * instances * sizes.memoryGiB);
        return {
          application,
          uid: "demo-" + i,
          namespace: i === 2 ? "spark-ml" : "spark-prod",
          owner: i === 2 ? "ml-user" : "demo-user",
          workflow: i === 1 ? "Daily warehouse" : "",
          image: "spark:3.5." + i,
          role,
          samples: 140,
          complete: 140,
          instances,
          minInstances: instances,
          podRequest: sizes,
          request: scale(1),
          used: scale(0.24 + i * 0.2),
          peak: scale(0.45 + i * 0.21),
          podPeak: amount(
            (2 * scale(0.3 + i * 0.1).cpu) / instances,
            sizes.memoryGiB * (0.45 + i * 0.2),
          ),
        };
      }),
    )
    .filter(
      (g) =>
        (!params.get("namespace") || params.get("namespace") === g.namespace) &&
        (["owner", "workflow", "image"] as const).every((k) =>
          g[k].toLowerCase().includes((params.get(k) || "").toLowerCase()),
        ) &&
        (!params.get("source") || params.get("source") === (g.workflow ? "workflow" : "direct")),
    );
  const r: Report = {
    groups,
    retentionDays: 30,
    bucketMinutes: Math.max(1, Math.ceil((to - from) / 60000 / 96)),
    pools: [],
    points: [],
  };
  for (let i = 0; i < 96; i++) {
    const at = new Date(from + ((to - from) * i) / 96).toISOString(),
      x = 0.62 + 0.24 * Math.sin(i / 6) + 0.07 * Math.sin(i * 1.4),
      y = 0.65 + 0.18 * Math.cos(i / 4);
    if (groups.length) {
      const total = (k: Metric) => groups.reduce((n, g) => n + g.request[k], 0);
      const a = total("cpu"),
        b = total("memoryGiB");
      r.points.push({
        at,
        request: amount(a, b),
        used: amount(a * x, b * y),
        peak: amount(a * (x + 0.1), b * (y + 0.06)),
        samples: 10,
        complete: 10,
      });
    }
    for (const pool of ["fixed", "elastic"]) {
      const c = pool === "fixed" ? 320 : 192,
        z = pool === "fixed" ? x : y;
      r.pools.push({
        pool,
        at,
        capacity: amount(c, c * 8),
        remaining: amount(c * (1 - z), c * 8 * (1 - y)),
        requested: amount(c * z, c * 8 * y),
        used: amount(c * z * 0.75, c * 5 * y),
      });
    }
  }
  return r;
}
