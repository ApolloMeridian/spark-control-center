import "@testing-library/jest-dom/vitest";
import { App } from "antd";
import { render, screen, fireEvent, cleanup } from "@testing-library/react";
import { it, expect, afterEach } from "vitest";
import { ResultGrid, compareCells } from "./components/ResultGrid";
afterEach(cleanup);
it("compares numerical cells and keeps 64-bit identifiers intact", () => {
  expect(compareCells("9", "12")).toBeLessThan(0);
  expect(compareCells("9007199254740993", "9007199254740992")).toBeGreaterThan(
    0,
  );
  expect(compareCells(null, 0)).toBeLessThan(0);
});
it("filters rows and opens a nested value", () => {
  render(
    <App>
      <ResultGrid
        en
        columns={["id", "data"]}
        rows={[
          [1, "old"],
          [2, { key: "Nested" }],
        ]}
      />
    </App>,
  );
  fireEvent.change(screen.getByPlaceholderText("Filter rows"), {
    target: { value: "nested" },
  });
  expect(screen.queryByText("old")).toBeNull();
  fireEvent.click(screen.getByText('{"key":"Nested"}'));
  expect(screen.getByRole("dialog")).toHaveTextContent("Nested");
});
