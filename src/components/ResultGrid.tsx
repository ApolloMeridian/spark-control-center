import {
  App,
  Button,
  Drawer,
  Input,
  Select,
  Space,
  Table,
  Typography,
} from "antd";
import { useEffect, useMemo, useState } from "react";

export interface TabularData {
  columns: string[];
  rows: unknown[][];
  truncated?: boolean;
}
const display = (value: unknown) =>
  value == null
    ? "NULL"
    : typeof value === "string"
      ? value
      : JSON.stringify(value);
const collator = new Intl.Collator(undefined, { numeric: true });
export function compareCells(a: unknown, b: unknown) {
  if (a == null || b == null) return a == null ? (b == null ? 0 : -1) : 1;
  const number = (v: unknown) =>
    typeof v === "number" ||
    (typeof v === "string" && /^-?\d{1,14}(\.\d+)?$/.test(v));
  return number(a) && number(b)
    ? Number(a) - Number(b)
    : collator.compare(display(a), display(b));
}
export function ResultGrid({
  columns,
  rows,
  en,
  pageOnly = false,
  externalFilter = false,
}: TabularData & {
  en: boolean;
  pageOnly?: boolean;
  externalFilter?: boolean;
}) {
  const [filter, setFilter] = useState("");
  const [chosen, choose] = useState<number[]>();
  const [cell, setCell] = useState<{ title: string; value: string }>();
  const [selected, select] = useState<React.Key[]>([]);
  const { message } = App.useApp();
  const visible = chosen ?? columns.map((_, i) => i);
  const visibleKey = visible.join(",");
  useEffect(() => {
    select([]);
    setCell(undefined);
  }, [filter, rows, visibleKey]);
  const data = useMemo(
    () =>
      rows
        .map((cells, id) => ({ cells, id }))
        .filter(
          ({ cells }) =>
            !filter ||
            visible.some((i) =>
              display(cells[i]).toLowerCase().includes(filter.toLowerCase()),
            ),
        ),
    [filter, rows, visibleKey],
  );
  async function copy() {
    const keys = new Set(selected);
    const safe = (v: unknown) =>
      display(v)
        .replace(/[\t\r\n]/g, " ")
        .replace(/^(\s*[=+@-])/, "'$1");
    const lines = [
      visible.map((i) => safe(columns[i])).join("\t"),
      ...data
        .filter((r) => keys.has(r.id))
        .map((r) => visible.map((i) => safe(r.cells[i])).join("\t")),
    ];
    try {
      await navigator.clipboard.writeText(lines.join("\n"));
      message.success(en ? "Rows copied" : "已复制所选行");
    } catch {
      message.error(en ? "Copy failed" : "复制失败");
    }
  }
  return (
    <div className="result-grid">
      <Space wrap style={{ marginBottom: 8 }}>
        {!externalFilter && (
          <Input.Search
            allowClear
            value={filter}
            placeholder={
              pageOnly
                ? en
                  ? "Filter this page"
                  : "筛选本页"
                : en
                  ? "Filter rows"
                  : "筛选行"
            }
            onChange={(e) => setFilter(e.target.value)}
          />
        )}
        <Select
          style={{ width: 175 }}
          aria-label={en ? "Columns" : "显示列"}
          mode="multiple"
          allowClear
          maxTagCount={1}
          value={visible}
          onChange={(v) => choose(v.length ? v : undefined)}
          options={columns.map((label, value) => ({ value, label }))}
        />
        <Button disabled={!selected.length} onClick={copy}>
          {en ? "Copy rows" : "复制所选行"} ({selected.length})
        </Button>
        {!externalFilter && (
          <Typography.Text type="secondary">
            {data.length} / {rows.length}
            {pageOnly ? (en ? " · Page only" : " · 仅本页") : ""}
          </Typography.Text>
        )}
      </Space>
      <Table
        size="small"
        rowKey="id"
        scroll={{ x: "max-content", y: 400 }}
        pagination={
          data.length > 50 ? { pageSize: 50, showSizeChanger: false } : false
        }
        rowSelection={{ selectedRowKeys: selected, onChange: select }}
        dataSource={data}
        columns={visible.map((i) => ({
          title: columns[i],
          key: i,
          sorter: (a, b) => compareCells(a.cells[i], b.cells[i]),
          render: (_, row) => (
            <button
              className="result-cell"
              onClick={() =>
                setCell({ title: columns[i], value: display(row.cells[i]) })
              }
            >
              {display(row.cells[i])}
            </button>
          ),
        }))}
      />
      <Drawer
        title={cell?.title}
        open={!!cell}
        onClose={() => setCell(undefined)}
        width={560}
      >
        {cell && (
          <Typography.Paragraph
            copyable
            style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}
          >
            {cell.value}
          </Typography.Paragraph>
        )}
      </Drawer>
    </div>
  );
}
