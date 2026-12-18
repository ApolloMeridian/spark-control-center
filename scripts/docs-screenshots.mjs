// Run npm run build, then node scripts/docs-screenshots.mjs.
// QA_BROWSER selects a Chromium executable. Review .qa/docs before copying
// the captures to docs/images. All requests are handled locally.
import assert from "node:assert/strict";
import { chromium } from "playwright-core";
import { resolve, extname, sep } from "node:path";
import { mkdir } from "node:fs/promises";

const root = resolve("dist");
const out = resolve(process.env.QA_OUTPUT || ".qa/docs");
await mkdir(out, { recursive: true });
const base = "http://127.0.0.1:5162";
const sql = `SELECT region, COUNT(*) AS orders,
       SUM(amount) AS revenue,
       ROUND(AVG(amount), 2) AS avg_order
FROM polaris.analytics.orders
WHERE order_date = DATE '2026-12-15'
GROUP BY region
ORDER BY revenue DESC;`;
const rows = [
  ["Asia Pacific", 1642, 205250, 125],
  ["Europe", 1280, 153600, 120],
  ["North America", 1170, 140400, 120],
  ["Latin America", 520, 45500, 87.5],
];
const table = "polaris.analytics.orders";
const fields = [
  ["order_id", "long"],
  ["order_date", "date"],
  ["customer_id", "string"],
  ["region", "string"],
  ["amount", "decimal(12,2)"],
  ["status", "string"],
].map(([name, type], i) => ({ name, type, id: i + 1 }));
const stamps = [0, 1, 2].map((i) =>
  new Date(Date.UTC(2026, 11, 16 - i, 1, 30)).toISOString(),
);
const snapshots = stamps.map((t, i) => ({
  "snapshot-id": String(7198120012456085103n - BigInt(i) * 374512957n),
  "timestamp-ms": Date.parse(t),
  operation: "append",
  refs: [["main"], ["daily_close"], []][i],
  summary: {
    "total-records": String(184620 - i * 4612),
    "total-data-files": String(322 - i * 8),
    "total-files-size": String(34845120 - i * 753817),
  },
}));
const versions = stamps.map((updatedAt, i) => ({
  id: "sales",
  name: "Regional sales",
  version: 3 - i,
  sql:
    i === 0
      ? sql
      : sql.replace("2026-12-15", ["", "2026-12-14", "2026-12-13"][i]),
  updatedAt,
}));
const query = {
  id: "sales-run",
  state: "succeeded",
  statementType: "SELECT",
  statementPreview: sql,
  tables: [table],
  rowCount: rows.length,
  pages: 1,
  columns: ["region", "orders", "revenue", "avg_order"].map(
    (columnName, i) => ({
      columnName,
      dataType: ["STRING", "BIGINT", "DECIMAL", "DECIMAL"][i],
    }),
  ),
  resultState: "available",
  createdAt: "2026-12-16T02:02:00Z",
  startedAt: "2026-12-16T02:02:01Z",
  finishedAt: "2026-12-16T02:02:09Z",
  durationMs: 9000,
  timings: { sessionMs: 1250, engineMs: 6350, resultMs: 400, reused: false },
  cost: {
    seconds: 8,
    coreSeconds: 48,
    gibSeconds: 128,
    samples: 2,
    maxExecutors: 2,
  },
};
const user = {
  id: "editor",
  displayName: "Alice",
  tenantId: "admin",
  username: "alice",
  role: "admin",
  permissions: {
    sqlQuery: true,
    sqlManage: true,
    objectStorage: true,
    workflowsRead: true,
    workflowsWrite: true,
    allNamespaces: true,
    namespaces: [],
    submit: true,
    templates: true,
    alertsRead: true,
  },
};
const preview = {
  columns: fields.map((f) => f.name),
  version: "v1",
  truncated: true,
  rows: [],
  complete: false,
  counts: [],
  hits: [],
};
const matches = [271, 1592, 2940, 4831, 6951].map((n, i) => [
  String(90000 + n),
  "2026-12-15",
  i % 2 ? "C-2710" : "C-1854",
  i % 2 ? "Europe" : "Asia Pacific",
  ["89.50", "246.00", "56.00", "124.50", "90.00"][i],
  "paid",
]);
const browser = await chromium.launch({
  executablePath:
    process.env.QA_BROWSER ||
    (process.platform === "win32"
      ? "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe"
      : undefined),
});
const page = await browser.newPage({
  viewport: { width: 1440, height: 1080 },
  locale: "en-US",
  timezoneId: "UTC",
});
const errors = [];
page.on("pageerror", (e) => errors.push(e.message));
page.setDefaultTimeout(8000);
const button = (name) =>
  page.getByRole("button", { name, exact: true }).first();
const tab = (name) => page.getByRole("tab", { name, exact: true }).first();
const capture = async (name, locator = page) => {
  await page.mouse.move(2, 2);
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(550);
  assert.deepEqual(errors, []);
  await locator.screenshot({
    path: resolve(out, name + "-1440.png"),
    animations: "disabled",
    ...(locator === page ? { fullPage: true } : {}),
  });
  console.log(name);
};
try {
  await page.addInitScript(() => {
    localStorage.setItem(
      "spark-console-session",
      JSON.stringify({ username: "alice", role: "admin" }),
    );
    localStorage.setItem("spark-console-locale", "en-US");
  });
  let localDemo = false;
  await page.route("**/*", async (route) => {
    const req = route.request(),
      url = new URL(req.url()),
      p = url.pathname;
    if (url.origin !== base) return route.abort();
    if (p === "/config/config.js")
      return route.fulfill({
        contentType: "application/javascript",
        body:
          "window.__SPARK_CONTROL_CENTER_CONFIG__ = " +
          JSON.stringify({
            dataMode: localDemo ? "mock" : "api",
            auth: { mode: localDemo ? "mock" : "local" },
            cluster: { name: "Spark Lab" },
            features: { sql: true, objectStorage: true },
          }),
      });
    if (p.startsWith("/api/")) {
      const endpoint = p.replace(/^\/api\/v1\//, "");
      if (endpoint === "sql/queries" && req.method() === "POST")
        assert.equal(
          req
            .postDataJSON()
            .sql.replaceAll("\r\n", "\n")
            .trim()
            .replace(/;$/, ""),
          sql.slice(0, -1),
        );
      const project = {
        id: "sales",
        name: "Retail analytics",
        tenantId: "admin",
        description: "Daily sales and customer data",
        createdBy: "alice",
        createdAt: stamps[2],
      };
      const nodes = [
        "Load orders",
        "Aggregate sales",
        "Check data quality",
        "Publish report",
      ].map((name, i) => ({
        id: ["load", "daily", "quality", "report"][i],
        name,
        namespace: "spark-prod",
        kind: i === 1 ? "sql" : "spark",
        manifest:
          i === 1
            ? `SELECT region, COUNT(*) AS orders,
       SUM(amount) AS revenue
FROM polaris.analytics.orders
WHERE order_date = DATE '{{businessDate}}'
GROUP BY region;`
            : "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: daily-sales",
        parameters: [
          { name: "businessDate", type: "string", default: "$[yyyy-MM-dd-1]" },
        ],
        values: {},
        strategy: "parallel",
        nameSuffix: i !== 1,
        retries: 1,
        timeoutMinutes: 30,
        x: [18, 260, 260, 502][i],
        y: [99, 20, 175, 99][i],
        dependsOn: [[], ["load"], ["load"], ["daily", "quality"]][i],
      }));
      const flow = {
        id: "regional",
        projectId: "sales",
        tenantId: "admin",
        name: "Daily sales pipeline",
        description: "Aggregate and check yesterday’s orders",
        version: 3,
        enabled: true,
        strategy: "serial_wait",
        timeZone: "UTC",
        maxParallel: 2,
        timeoutMinutes: 90,
        nodes,
        createdBy: "alice",
        updatedAt: stamps[0],
      };
      const audits = [
        ["SQL_FINISH", "sales-run", "Regional sales query completed"],
        ["SQL_SUBMIT", "sales-run", "Query accepted"],
        ["WORKFLOW_TRIGGER", "Daily sales pipeline", "Manual run requested"],
        ["SCHEDULE_SAVE", "Daily sales pipeline", "Daily schedule updated"],
        ["SUBMIT", "parquet-to-iceberg", "SparkApplication submitted"],
        ["WORKFLOW_RESTORE", "Daily sales pipeline", "Restored version 3"],
      ].map(([operation, applicationName, message], i) => ({
        id: String(i),
        applicationName,
        operation,
        operator: "alice",
        namespace: "spark-prod",
        tenantId: "admin",
        result: "SUCCESS",
        timestamp: new Date(
          Date.parse(query.finishedAt) - i * 60000,
        ).toISOString(),
        message,
      }));
      const data = {
        audit: { items: audits, total: audits.length },
        tenants: [{ id: "admin", name: "Data platform", createdAt: stamps[2] }],
        projects: [project],
        "projects/sales/workflows": [flow],
        "projects/sales/workflows/regional": flow,
        "projects/sales/schedules": [],
        "projects/sales/runs": [],
        templates: [],
        "auth/me": user,
        "sql/catalog": { name: "polaris" },
        "sql/namespaces": url.searchParams.has("parent")
          ? []
          : ["polaris.analytics", "polaris.finance", "polaris.staging"],
        "sql/tables": ["customers", "order_items", "orders", "products"].map(
          (t) => ({ table: "polaris.analytics." + t }),
        ),
        "sql/views": [{ table: "polaris.analytics.daily_sales" }],
        "sql/table": {
          "current-schema-id": 1,
          "format-version": 2,
          "current-snapshot": snapshots[0],
          schemas: [{ "schema-id": 1, fields }],
        },
        "sql/table/evolution": {
          schemas: [],
          "partition-specs": [],
          "sort-orders": [],
        },
        "sql/table/snapshots": { snapshots, hasNext: false },
        "sql/scripts": [versions[0]],
        "sql/scripts/sales/versions": versions,
        "sql/grants": {
          grants: [
            {
              userId: "user-1",
              table,
              scope: "table",
              actions: ["read", "metadataRead", "snapshotRead"],
              tableUuid: "8ecb1b55-f6df-484b-9fb3-629136806c36",
            },
            {
              userId: "user-2",
              table: "polaris.analytics.daily_sales",
              scope: "view",
              actions: ["read", "metadataRead"],
            },
          ],
          users: [
            { id: "user-1", name: "Morgan", tenant: "Analytics" },
            { id: "user-2", name: "Robin", tenant: "Reporting" },
          ],
          catalogAdmin: true,
        },
        "sql/queries":
          req.method() === "POST"
            ? query
            : {
                queries: [
                  query,
                  {
                    ...query,
                    id: "previous",
                    statementPreview: "SELECT COUNT(*) FROM analytics.orders",
                    rowCount: 1,
                    createdAt: stamps[1],
                    resultState: "expired",
                  },
                ],
                hasNext: false,
              },
        "sql/queries/sales-run": query,
        "sql/queries/sales-run/pages/1": { rows },
        "sql/queries/sales-run/statement": { sql },
        "object-storage/connections": {
          connections: [
            {
              id: "minio",
              name: "MinIO",
              provider: "s3",
              roots: [
                {
                  bucket: "lakehouse",
                  prefix: "",
                  actions: [
                    "list",
                    "read",
                    "download",
                    "upload",
                    "edit",
                    "copy-source",
                    "copy-destination",
                    "delete",
                  ],
                },
              ],
            },
          ],
          textMaxBytes: 1048576,
          maxUploadBytes: 17179869184,
          maxDownloadBytes: 17179869184,
          partSizeBytes: 8388608,
        },
        "object-storage/objects": {
          objects: [
            "archive/",
            "manifests/",
            "daily_sales.sql",
            "orders.parquet",
            "orders.avro",
            "products.orc",
            "sales_report.py",
          ].map((key, i) => ({
            key,
            modified: i < 2 ? "" : stamps[i % 3],
            size: [0, 0, 1290, 1896008, 2635211, 695102, 8536][i],
            directory: i < 2,
            version: "v1",
          })),
          total: 7,
          page: 1,
        },
        "object-storage/operations": { items: [], total: 0 },
        "object-storage/preview":
          req.method() === "POST"
            ? {
                ...preview,
                complete: true,
                matched: 5,
                scanned: 7001,
                counts: [3, 2, 0],
                rows: matches,
                hits: [271, 1592, 2940, 4831, 6951].map((row) => ({
                  row,
                  column: "customer_id",
                })),
              }
            : { ...preview, rows: matches },
      }[endpoint];
      if (data === undefined) errors.push("Missing route " + endpoint);
      return route.fulfill({ json: data ?? [] });
    }
    const path = resolve(
      root,
      p.startsWith("/assets/") ? p.slice(1) : "index.html",
    );
    if (!path.startsWith(root + sep)) return route.abort();
    return route.fulfill({
      path,
      contentType: {
        ".css": "text/css",
        ".js": "application/javascript",
        ".html": "text/html",
        ".ttf": "font/ttf",
      }[extname(path)],
    });
  });
  await page.goto(base + "/sql");
  await button("Namespace polaris.analytics").click();
  await button("Table " + table).click();
  await page.locator(".monaco-editor .view-line").first().waitFor();
  await page.locator(".sql-worksheet-tabs .ant-tabs-nav-add").first().click();
  await tab("SQL 2").waitFor();
  await page.locator(".monaco-editor .view-lines").first().click();
  await page.keyboard.press("Control+A");
  for (const [i, line] of sql.split("\n").entries()) {
    if (i) {
      await page.keyboard.press("Enter");
      await page.keyboard.press("Shift+Home");
    }
    await page.keyboard.insertText(line);
  }
  await page.keyboard.press("Control+Home");
  await page.getByText("Spark SQL", { exact: true }).first().click();
  await button("Run query").click();
  await page.locator(".result-cell").first().waitFor();
  await capture("sql-workspace");
  await button("Inspect table").click();
  await tab("Snapshots and references").click();
  await button("Compare from").nth(0).waitFor();
  await page.getByRole("button", { name: "Compare from" }).nth(1).click();
  await capture("sql-snapshots", page.locator(".ant-drawer-content").last());
  await page.locator(".ant-drawer-close").last().click();
  await tab("History").click();
  await button("Expand row").click();
  await page.locator(".sql-history-text").first().waitFor();
  await page.setViewportSize({ width: 1760, height: 1020 });
  await capture("sql-history", page.locator(".sql-main .ant-card").last());
  await tab("Table grants").click();
  await button("Edit").click();
  await page.getByText("Advanced privileges", { exact: true }).click();
  await page.getByText("Pin to the current object UUID").waitFor();
  await capture("sql-grants", page.locator(".sql-main .ant-card").last());
  await page.setViewportSize({ width: 1440, height: 950 });
  await button("Scripts").click();
  await button("Versions").click();
  await page.getByText("Current", { exact: true }).first().waitFor();
  await page
    .locator(".ant-drawer .ant-collapse-header")
    .filter({ hasText: "v2" })
    .first()
    .click();
  await capture("sql-versions", page.locator(".ant-drawer-content").last());
  await page.setViewportSize({ width: 1440, height: 850 });
  await page.goto(base + "/object-storage");
  await page.getByText("orders.parquet", { exact: true }).first().waitFor();
  await capture("object-storage");
  await page.getByText("orders.parquet", { exact: true }).first().click();
  const input = page.getByLabel("Search values");
  await input.fill("C-1854\nC-2710\nC-9190");
  await input.press("Control+Enter");
  await page.getByText(/5 matched/).waitFor();
  await page.setViewportSize({ width: 1440, height: 730 });
  await capture("storage-preview", page.locator(".ant-drawer-content").last());
  await page.setViewportSize({ width: 1440, height: 1080 });
  await page.goto(base + "/projects");
  await button("Edit Daily sales pipeline").click();
  await page
    .locator('[data-workflow-node="daily"] .workflow-node-body')
    .click();
  await tab("Spark SQL").waitFor();
  await capture("workflow-sql");
  await tab("Spark SQL").scrollIntoViewIfNeeded();
  await page
    .locator(".ant-modal textarea.yaml-editor")
    .scrollIntoViewIfNeeded();
  await capture("workflow-sql-task", page.locator(".ant-modal-content").last());
  await page.goto(base + "/audit");
  await page.getByText("SQL_FINISH", { exact: true }).first().waitFor();
  await page.setViewportSize({ width: 1440, height: 820 });
  await capture("audit");
  localDemo = true;
  await page.clock.setFixedTime(new Date("2026-09-15T02:10:00Z"));
  await page.setViewportSize({ width: 1440, height: 1000 });
  await page.goto(base + "/overview");
  await page.locator(".stat-card").first().waitFor();
  await capture("overview");
  await page.getByText("Capacity & efficiency", { exact: true }).click();
  await page.locator(".ant-table-row").first().waitFor();
  await capture("capacity");
  await page.goto(base + "/applications");
  await page.getByText("parquet-to-iceberg", { exact: true }).first().waitFor();
  await capture("applications");
  await page.getByText("parquet-to-iceberg", { exact: true }).first().click();
  await tab("Resources").click();
  await page.getByText("Historical usage", { exact: true }).first().waitFor();
  await page.waitForTimeout(700);
  await capture("detail");
  for (const [route, txt] of [
    ["templates", "Streaming baseline"],
    ["alerts", "Repeated Kubernetes failures or retries detected"],
    ["submit", "SparkApplication"],
  ]) {
    await page.goto(base + "/" + route);
    await page.getByText(txt).first().waitFor();
    await capture(route);
  }
} catch (e) {
  console.error(errors, (await page.locator("body").innerText()).slice(-900));
  throw e;
} finally {
  await browser.close();
}
