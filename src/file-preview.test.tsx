import "@testing-library/jest-dom/vitest";
import { App } from "antd";
import { render, screen, fireEvent, cleanup } from "@testing-library/react";
import { it, expect, afterEach, vi } from "vitest";
import { FilePreview } from "./components/FilePreview";
import type {
  DataPreview,
  PreviewSearch,
  StorageTarget,
} from "./objectStorage";

afterEach(cleanup);
const target = { connection: "minio", bucket: "qa", key: "table.parquet" };
const sample: DataPreview = {
  columns: ["key"],
  rows: [["preview"]],
  version: "etag",
  scanned: 50,
  hits: [],
  matched: 0,
  counts: [],
  complete: false,
  truncated: true,
};
async function setup(
  scan: (q: PreviewSearch, signal?: AbortSignal) => Promise<DataPreview>,
) {
  const load = vi.fn(
    async (_: StorageTarget, q?: PreviewSearch, signal?: AbortSignal) =>
      q ? scan(q, signal) : sample,
  );
  const view = render(
    <App>
      <FilePreview en target={target} load={load} report={String} />
    </App>,
  );
  const input = await screen.findByLabelText("Search values");
  const submit = () =>
    fireEvent.click(screen.getByRole("button", { name: "Search entire file" }));
  return { load, view, input, submit };
}
it("searches only on demand and keeps per-key counts even beyond the returned rows", async () => {
  const { load, input, submit } = await setup(async () => ({
    ...sample,
    complete: true,
    scanned: 7001,
    counts: [52, 1, 0],
    matched: 53,
    hits: [{ column: "key", row: 351 }],
    rows: [["match"]],
  }));
  expect(screen.queryByPlaceholderText("Filter rows")).toBeNull();
  fireEvent.change(input, { target: { value: "match\nlast\nmatch\nmissing" } });
  expect(load).toHaveBeenCalledTimes(1);
  submit();
  expect(await screen.findByText("351")).toBeInTheDocument();
  expect(load.mock.calls[1][1]).toEqual({
    keys: ["match", "last", "missing"],
    exact: true,
    version: "etag",
  });
  expect(screen.getByText(/53 matched/)).toBeInTheDocument();
  expect(screen.getByText("last").parentElement).toHaveTextContent("1 row");
  fireEvent.click(screen.getByRole("button", { name: "Reset" }));
  expect(screen.getByText("preview")).toBeInTheDocument();
  expect(load).toHaveBeenCalledTimes(2);
});
it("does not turn a partial scan into a negative", async () => {
  const { input, submit } = await setup(async () => ({
    ...sample,
    counts: [0],
    rows: [],
  }));
  fireEvent.change(input, { target: { value: "missing" } });
  submit();
  expect(await screen.findByText(/Scan incomplete/)).toBeInTheDocument();
  expect(screen.queryByText(/No matching values/)).toBeNull();
});
it("cancels in-flight reads and prevents oversized searches", async () => {
  const { input, submit, load } = await setup(() => new Promise(() => {}));
  fireEvent.change(input, {
    target: { value: Array.from({ length: 21 }, (_, i) => i).join("\n") },
  });
  expect(
    screen.getByRole("button", { name: "Search entire file" }),
  ).toBeDisabled();
  fireEvent.change(input, { target: { value: "abc" } });
  submit();
  fireEvent.click(await screen.findByRole("button", { name: "Cancel scan" }));
  expect(load.mock.calls[1][2]?.aborted).toBe(true);
});
