import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { App } from "antd";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "./i18n";
import SqlPage from "./pages/SqlPage";
import { icebergMaintenanceSQL } from "./components/SqlCatalog";
import { minimalPermissions } from "./permissions";
import type { UserAccount } from "./types";

const auth = vi.hoisted(() => ({ session: null as UserAccount | null }));
vi.mock("./auth", () => ({ useAuth: () => auth }));
vi.mock("./components/SqlEditor", async () => {
  const { forwardRef } = await import("react");
  return { default: forwardRef(function MockEditor({ value, onChange }: { value: string; onChange: (text: string) => void }, _ref) {
    return <textarea aria-label="SQL" value={value} onChange={(event) => onChange(event.target.value)} />;
  }) };
});

afterEach(() => {
  auth.session = null;
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("opens generated catalog SQL on a separate worksheet and preserves the existing text", async () => {
  const user = userEvent.setup();
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([])));
  await act(async () => renderWorkspace());
  await user.click(screen.getByRole("tab", { name: "Catalog changes" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Qualified resource" }), { target: { value: "polaris.test-ns" } });
  await user.click(screen.getByRole("button", { name: "Insert SQL into editor" }));
  expect(await screen.findByRole("textbox", { name: "SQL" })).toHaveValue("CREATE NAMESPACE `polaris`.`test-ns`;");
  await user.click(screen.getByRole("tab", { name: /SQL 1/ }));
  expect(screen.getByRole("textbox", { name: "SQL" })).toHaveValue("SELECT 1 AS result");
}, 15000);

it("can grant access to a table without expanding the catalog", async () => {
  const user = userEvent.setup();
  auth.session = {
    id: "manager", tenantId: "admin", username: "manager", role: "admin", authSource: "local",
    disabled: false, displayName: "Manager", email: "", namespaces: [], createdAt: "", updatedAt: "",
    permissions: { ...minimalPermissions, sqlQuery: true, sqlManage: true },
  };
  const putGrant = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), window.location.origin).pathname;
    if (path.endsWith("/grants")) {
      if (init?.method === "PUT") putGrant(JSON.parse(String(init.body)));
      return Response.json({ grants: [], users: [{ id: "reader", name: "Reader User", tenant: "admin" }] });
    }
    return Response.json([]);
  }));
  await act(async () => renderWorkspace());
  await user.click(screen.getByRole("tab", { name: "Table grants" }));
  await user.click(screen.getByRole("combobox", { name: "Grant user" }));
  await user.click(await screen.findByText("Reader User (admin)", { exact: true, selector: ".ant-select-item-option-content" }));
  fireEvent.change(screen.getByRole("combobox", { name: "Catalog resource" }), { target: { value: "polaris.hidden-ns.events" } });
  await user.click(screen.getByRole("button", { name: "Save grant" }));
  expect(putGrant).toHaveBeenCalledWith(expect.objectContaining({ userId: "reader", table: "polaris.hidden-ns.events", scope: "table" }));
}, 15000);

it("quotes the namespace and table in generated maintenance procedure arguments", () => {
  expect(icebergMaintenanceSQL("polaris.events-ns.sales-table", "remove_orphan_files"))
    .toContain("table => '`events-ns`.`sales-table`', dry_run => true");
});

function renderWorkspace() {
  const getComputedStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation((element) => getComputedStyle(element));
  localStorage.setItem("spark-console-locale", "en-US");
  render(
    <I18nProvider>
      <App>
        <SqlPage />
      </App>
    </I18nProvider>,
  );
}

it("keeps the workspace usable when the catalog has no root namespaces", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(null)));
  await act(async () => renderWorkspace());
  expect(screen.getByRole("button", { name: "Catalog polaris" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "Run query" })).toBeEnabled();
});

it("keeps the workspace usable when the selected namespace has no child namespaces", async () => {
  const user = userEvent.setup();
  const fetchCatalog = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname.endsWith("/catalog")) return Response.json({ name: "polaris" });
    if (url.pathname.endsWith("/namespaces")) {
      return Response.json(url.searchParams.has("parent") ? null : ["polaris.analytics"]);
    }
    if (url.pathname.endsWith("/tables")) {
      return Response.json([{ table: "polaris.analytics.events", scope: "table" }]);
    }
    if (url.pathname.endsWith("/views")) {
      return Response.json([{ table: "polaris.analytics.events_view", scope: "view" }]);
    }
    return new Response(null, { status: 404 });
  });
  vi.stubGlobal("fetch", fetchCatalog);
  await act(async () => renderWorkspace());

  expect(fetchCatalog.mock.calls.some(([url]) => String(url).includes("/tables"))).toBe(false);
  await user.click(await screen.findByRole("button", { name: "Namespace polaris.analytics" }));
  expect(await screen.findByText("events", { exact: true })).toBeVisible();
  expect(screen.getByRole("button", { name: "View polaris.analytics.events_view" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Run query" })).toBeEnabled();
}, 15000);

it("asks for risk confirmation and resubmits the same SQL and request ID with the acknowledged risk", async () => {
  const user = userEvent.setup();
  const submissions: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname.endsWith("/catalog")) return Response.json({ name: "polaris" });
    if (url.pathname.endsWith("/namespaces")) return Response.json([]);
    if (url.pathname.endsWith("/queries")) {
      const submission = JSON.parse(String(init?.body));
      submissions.push(submission);
      if (submission.acknowledgedRisks) return Response.json({ id: "confirmed" }, { status: 202 });
      return Response.json({ code: "SQL_RISK_CONFIRMATION_REQUIRED", risks: [{ statement: 2, kind: "purge", resource: "polaris.qa.items" }] }, { status: 409 });
    }
    return Response.json({ id: "confirmed", state: "succeeded", resultState: "none", rowCount: 0, pages: 0 });
  }));
  await act(async () => renderWorkspace());
  await user.click(screen.getByRole("button", { name: "Run query" }));
  await waitFor(() => expect(screen.getByRole("dialog", { name: "Confirm SQL operations" })).toBeVisible());
  expect(screen.getByText("polaris.qa.items")).toBeVisible();
  expect(submissions).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: "Run SQL" }));
  expect(await screen.findByText("Succeeded")).toBeVisible();
  expect(submissions[1]).toEqual({ ...(submissions[0] as object), acknowledgedRisks: ["2:purge:polaris.qa.items"] });
}, 15000);

it("reconnects to the same query after a transient failure without resubmission", async () => {
  let sent = 0, reads = 0;
  // Keep recovery pending until the disconnected state has been observed, even on a slow runner.
  let recover!: () => void;
  const pending = new Promise<void>((resolve) => { recover = resolve; });
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const path = new URL(String(input), location.origin).pathname;
    if (path.endsWith("/queries")) {
      sent++;
      return Response.json({ id: "q-retry" }, { status: 202 });
    }
    if (path.endsWith("/queries/q-retry")) {
      reads++;
      if (reads === 1) return Response.json({ message: "Unavailable" }, { status: 503 });
      await pending;
      return Response.json({ id: "q-retry", state: "succeeded", pages: 0, steps: [] });
    }
    return Response.json([]);
  }));
  await act(async () => renderWorkspace());
  await userEvent.click(screen.getByRole("button", { name: "Run query" }));
  expect(await screen.findByRole("button", { name: "Reconnect" })).toBeVisible();
  await waitFor(() => expect(reads).toBe(2), { timeout: 6000 });
  await act(async () => recover());
  expect(await screen.findByText("Succeeded")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Reconnect" })).not.toBeInTheDocument();
  expect(sent).toBe(1);
}, 15000);

it("reuses the current worksheet key, rotates across tabs and shows engine timings", async () => {
  const keys: string[] = [];
  const revisions: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), location.origin);
      if (url.pathname.endsWith("/catalog"))
        return Response.json({ name: "polaris" });
      if (url.pathname.endsWith("/queries") && init?.method === "POST") {
        keys.push(JSON.parse(String(init.body)).worksheetId);
        revisions.push(JSON.parse(String(init.body)).worksheetRevision);
        return Response.json({ id: "q" + keys.length }, { status: 202 });
      }
      if (url.pathname.includes("/queries/"))
        return Response.json({
          id: url.pathname.split("/").at(-1),
          state: "succeeded",
          resultState: "none",
          rowCount: 0,
          pages: 0,
          createdAt: "2026-01-01T00:00:00Z",
          startedAt: "2026-01-01T00:00:01Z",
          finishedAt: "2026-01-01T00:00:03Z",
          durationMs: 2000,
          timings: { engineMs: 123 },
          cost: { seconds: 2, coreSeconds: 8, gibSeconds: 16, maxExecutors: 3 },
        });
      return Response.json([]);
    }),
  );
  await act(async () => renderWorkspace());
  const run = async (n: number) => {
    await userEvent.click(screen.getByRole("button", { name: "Run query" }));
    await waitFor(() => expect(keys.length).toBe(n));
    expect(await screen.findByText("8.00 core·s")).toBeInTheDocument();
    expect(
      await screen.findByText("Kyuubi execution 123 ms"),
    ).toBeInTheDocument();
  };
  await run(1);
  await run(2);
  expect(keys[0]).toMatch(/^[0-9a-f-]{36}$/);
  expect(keys[1]).toBe(keys[0]);
  fireEvent.click(
    document.querySelector(".sql-worksheet-tabs .ant-tabs-nav-add")!,
  );
  fireEvent.change(await screen.findByRole("textbox", { name: "SQL" }), {
    target: { value: "SELECT 2" },
  });
  await run(3);
  expect(keys[2]).not.toBe(keys[0]);
  expect(revisions).toEqual(["", "q1", ""]);
}, 20000);
