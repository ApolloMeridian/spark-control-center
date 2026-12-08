import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { App } from "antd";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "./i18n";
import SqlPage from "./pages/SqlPage";

vi.mock("./auth", () => ({ useAuth: () => ({ session: null }) }));
vi.mock("./components/SqlEditor", async () => {
  const { forwardRef } = await import("react");
  return { default: forwardRef(function MockEditor() { return <textarea aria-label="SQL" />; }) };
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

function renderWorkspace() {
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
});

it("asks for risk confirmation and resubmits the same SQL and request ID with the acknowledged risk", async () => {
  const user = userEvent.setup();
  const getComputedStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation((element) => getComputedStyle(element));
  const submissions: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname.endsWith("/namespaces")) return Response.json([]);
    if (url.pathname.endsWith("/queries")) {
      const submission = JSON.parse(String(init?.body));
      submissions.push(submission);
      if (submission.acknowledgedRisks) return Response.json({ id: "confirmed" }, { status: 202 });
      return Response.json({ code: "SQL_RISK_CONFIRMATION_REQUIRED", risks: [{ statement: 2, kind: "purge", resource: "polaris.qa.items" }] }, { status: 409 });
    }
    return Response.json({ id: "confirmed", state: "succeeded", resultState: "none", rowCount: 0, pages: 0 });
  }));
  renderWorkspace();
  await user.click(screen.getByRole("button", { name: "Run query" }));
  await waitFor(() => expect(screen.getByRole("dialog", { name: "Confirm SQL operations" })).toBeVisible());
  expect(screen.getByText("polaris.qa.items")).toBeVisible();
  expect(submissions).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: "Run SQL" }));
  expect(await screen.findByText("Succeeded")).toBeVisible();
  expect(submissions[1]).toEqual({ ...(submissions[0] as object), acknowledgedRisks: ["2:purge:polaris.qa.items"] });
});
