import { Select, Tag, App, Button, Card, Drawer, Dropdown, Empty, Input, Space, Spin, Tabs, Typography } from "antd";
import {
  DatabaseOutlined, FolderOutlined, RightOutlined, TableOutlined, EyeOutlined,
} from "@ant-design/icons";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties, PointerEvent as ReactPointerEvent } from "react";
import { apiUrl } from "../runtimeConfig";
import { formatTimestamp } from "../utils";

export class SqlRequestError extends Error {
  constructor(readonly status: number, readonly payload: Record<string, unknown>, message: string) {
    super(message);
  }
}

export async function sqlRequest<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(apiUrl("/v1/sql" + path), { ...options, credentials: "same-origin" });
  if (response.status === 401) window.dispatchEvent(new Event("spark-console:unauthorized"));
  const data = await response.json().catch(() => null);
  if (!response.ok) throw new SqlRequestError(response.status, data ?? {}, data?.message ?? response.statusText);
  return data as T;
}

type Kind = "catalog" | "namespace" | "table" | "view";
export type CatalogNode = { name: string; kind: Kind };
type Schema = { "schema-id": number; fields: { name: string; type: unknown; required: boolean }[] };
type Metadata = {
  "current-schema-id"?: number;
  "current-version-id"?: number;
  versions?: { "version-id": number; "schema-id": number }[];
  comment?: string;
  schemas: Schema[];
  "format-version"?: number;
  "current-snapshot"?: Snapshot | null;
  properties?: Record<string, string>;
};
type TableEvolution = {
  schemas: Schema[];
  "partition-specs": { "spec-id": number; fields: { name: string; transform: string }[] }[];
  "sort-orders": { "order-id": number; fields: { "source-id": number; transform: string; direction: string }[] }[];
};
type Snapshot = {
  "snapshot-id": string;
  "parent-snapshot-id"?: string;
  "schema-id"?: number;
  "timestamp-ms": number;
  operation?: string;
  summary: Record<string, string>;
  refs?: string[] | null;
};
type SnapshotPage = { snapshots: Snapshot[]; hasNext: boolean };

function TableSnapshots({ name, en, onInsert }: { name: string; en: boolean; onInsert: (text: string) => void }) {
  const [page, setPage] = useState(1);
  const [attempt, retry] = useState(0);
  const [data, setData] = useState<SnapshotPage>();
  const [base, compare] = useState<Snapshot>();
  const [refName, setRefName] = useState("");
  const [kind, setKind] = useState("TAG");
  const validRef =
    /^[a-zA-Z_][a-zA-Z0-9_]{0,63}$/.test(refName) &&
    refName.toLowerCase() !== "main";
  const metrics = [
    ["total-records", "Rows", "行数"],
    ["total-data-files", "Files", "文件"],
    ["total-files-size", "Bytes", "字节"],
  ];
  useEffect(() => {
    compare(undefined);
    setPage(1);
    setRefName("");
  }, [name]);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ name, page: String(page) });
    setData(undefined);
    setFailed(false);
    void sqlRequest<SnapshotPage>(`/table/snapshots?${params}`, { signal: controller.signal })
      .then((result) => { if (!controller.signal.aborted) setData(result); })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [name, page, attempt]);
  if (failed) return <Button size="small" onClick={() => retry(attempt + 1)}>{en ? "Retry snapshots" : "重试加载快照"}</Button>;
  if (!data) return <Spin size="small" />;
  if (!data.snapshots.length && page === 1) return <Typography.Text type="secondary">{en ? "No snapshots" : "暂无快照"}</Typography.Text>;
  return (
    <Space direction="vertical" className="sql-full-width" size="small">
      <Space.Compact style={{ width: "100%" }}>
        <Select
          value={kind}
          onChange={setKind}
          options={["TAG", "BRANCH"].map((value) => ({ value, label: value }))}
        />
        <Input
          value={refName}
          maxLength={64}
          onChange={(e) => setRefName(e.target.value)}
          placeholder={en ? "New reference name" : "新引用名称"}
        />
      </Space.Compact>
      {base && (
        <Tag closable onClose={() => compare(undefined)} color="blue">
          {en ? "Baseline" : "对比基准"} {base["snapshot-id"]}
        </Tag>
      )}
      {data.snapshots.map((item) => (
        <div
          key={item["snapshot-id"]}
          className="sql-snapshot"
          style={{
            borderLeft: "3px solid " + (base === item ? "#1677ff" : "#b8c8dc"),
            paddingLeft: 10,
          }}
        >
          <Space wrap>
            <Tag color={item.operation === "delete" ? "red" : "geekblue"}>
              {item.operation || "snapshot"}
            </Tag>
            {item["schema-id"] != null && (
              <span>Schema {item["schema-id"]}</span>
            )}
          </Space>
          <Typography.Text code copyable>
            {item["snapshot-id"]}
          </Typography.Text>
          <Typography.Text type="secondary">
            {formatTimestamp(new Date(item["timestamp-ms"]))}
          </Typography.Text>
          {item["parent-snapshot-id"] && (
            <Typography.Text type="secondary">
              {en ? "Parent" : "父快照"} · {item["parent-snapshot-id"]}
            </Typography.Text>
          )}
          <Space wrap>
            {metrics.map(([k, label, zh]) => {
              const value = item.summary?.[k],
                prev = base?.summary?.[k];
              if (!value) return null;
              const diff =
                base &&
                base["snapshot-id"] !== item["snapshot-id"] &&
                prev &&
                /^\d+$/.test(value) &&
                /^\d+$/.test(prev)
                  ? BigInt(value) - BigInt(prev)
                  : undefined;
              return (
                <span key={k}>
                  {en ? label : zh} <b>{value}</b>{" "}
                  {diff !== undefined && (
                    <Tag color={diff < 0 ? "orange" : "green"}>
                      {diff > 0 ? "+" : ""}
                      {String(diff)}
                    </Tag>
                  )}
                </span>
              );
            })}
          </Space>
          {item.refs?.length ? (
            <Typography.Text ellipsis={{ tooltip: item.refs.join(", ") }}>
              {item.refs.join(", ")}
            </Typography.Text>
          ) : null}
          <Space wrap>
            <Button size="small" onClick={() => compare(item)}>
              {en ? "Compare from" : "设为对比基准"}
            </Button>
            <Button
              size="small"
              disabled={!validRef}
              onClick={() =>
                onInsert(
                  "ALTER TABLE " +
                    quoteRelation(name) +
                    " CREATE " +
                    kind +
                    " " +
                    quote(refName) +
                    " AS OF VERSION " +
                    item["snapshot-id"] +
                    ";",
                )
              }
            >
              {en ? "Create " : "生成 "}
              {kind}
            </Button>
            <Button
              size="small"
              onClick={() =>
                onInsert(
                  maintenanceCall(
                    name,
                    "cherrypick_snapshot",
                    ", " + item["snapshot-id"],
                  ),
                )
              }
            >
              {en ? "Cherry-pick SQL" : "生成拣选 SQL"}
            </Button>
            <Button
              size="small"
              onClick={() =>
                onInsert(
                  `SELECT * FROM ${quoteRelation(name)} VERSION AS OF ${item["snapshot-id"]} LIMIT 100;`,
                )
              }
            >
              VERSION AS OF
            </Button>
            <Button
              size="small"
              onClick={() =>
                onInsert(
                  maintenanceCall(
                    name,
                    "rollback_to_snapshot",
                    `, ${item["snapshot-id"]}`,
                  ),
                )
              }
            >
              {en ? "Generate rollback SQL" : "生成回滚 SQL"}
            </Button>
          </Space>
        </div>
      ))}
      <Space>
        <Button
          size="small"
          disabled={page === 1}
          onClick={() => setPage(page - 1)}
        >
          {en ? "Previous" : "上一页"}
        </Button>
        <Button
          size="small"
          disabled={!data.hasNext}
          onClick={() => setPage(page + 1)}
        >
          {en ? "Next" : "下一页"}
        </Button>
      </Space>
    </Space>
  );
}

function TableMetadata({ data, name, en, onInsert }: { data: Metadata; name: string; en: boolean; onInsert: (text: string) => void }) {
  const [evolution, setEvolution] = useState<TableEvolution>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void sqlRequest<TableEvolution>(`/table/evolution?${new URLSearchParams({ name })}`, { signal: controller.signal })
      .then((data) => { if (!controller.signal.aborted) setEvolution(data); })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [name, attempt]);
  const current = data["current-snapshot"];
  const details = <Space direction="vertical" className="sql-full-width" size="small">
    {data["format-version"] ? <Typography.Text strong>{en ? "Iceberg format" : "Iceberg 格式"} v{data["format-version"]}</Typography.Text> : null}
    {current && <div className="sql-snapshot">
      <Typography.Text type="secondary">{en ? "Current snapshot" : "当前快照"}</Typography.Text>
      <Typography.Text code copyable>{current["snapshot-id"]}</Typography.Text>
      {Object.entries({
        "total-records": en ? "Rows" : "总行数", "total-data-files": en ? "Data files" : "数据文件",
        "total-delete-files": en ? "Delete files" : "删除文件", "total-files-size": en ? "Data bytes" : "数据字节数",
      }).map(([key, label]) => <Typography.Text key={key}>{label} · {current.summary[key] ?? "—"}</Typography.Text>)}
    </div>}
    {Object.entries(data.properties ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([key, value]) =>
      <div className="sql-property" key={key}><code>{key}</code><span>{value}</span></div>)}
  </Space>;
  const plans = evolution ? <Space direction="vertical" className="sql-full-width">
    <Typography.Text strong>{en ? "Schema versions" : "Schema 版本"}</Typography.Text>
    {(evolution.schemas ?? []).map((schema) => <details key={schema["schema-id"]}>
      <summary>{`#${schema["schema-id"]} · ${schema.fields.length} ${en ? "columns" : "列"}`}</summary>
      {schema.fields.map((field) => <div key={field.name} className="sql-property"><code>{field.name}</code><span>{typeof field.type === "string" ? field.type : JSON.stringify(field.type)}</span></div>)}
    </details>)}
    <Typography.Text strong>{en ? "Partition specs" : "分区规范"}</Typography.Text>
    {(evolution["partition-specs"] ?? []).map((spec) => <div key={spec["spec-id"]} className="sql-property">
      <code>#{spec["spec-id"]}</code><span>{spec.fields.map((field) => `${field.name} · ${field.transform}`).join(", ") || "—"}</span></div>)}
    <Typography.Text strong>{en ? "Sort orders" : "排序规则"}</Typography.Text>
    {(evolution["sort-orders"] ?? []).map((order) => <div key={order["order-id"]} className="sql-property">
      <code>#{order["order-id"]}</code><span>{order.fields.map((field) => `#${field["source-id"]} ${field.transform} ${field.direction}`).join(", ") || "—"}</span></div>)}
  </Space> : failed ? <Button onClick={() => { setFailed(false); setAttempt((old) => old + 1); }}>{en ? "Retry loading metadata" : "重试加载元数据"}</Button> : <Spin size="small" />;
  return <Tabs size="small" items={[
    { key: "overview", label: en ? "Overview" : "概览", children: details },
    { key: "evolution", label: en ? "Schema and evolution" : "结构与演进", children: plans },
    { key: "snapshots", label: en ? "Snapshots and references" : "快照与引用", children: <>
      <Button size="small" onClick={() => onInsert(icebergMaintenanceSQL(name, "expire_snapshots"))}>{en ? "Generate expiration SQL" : "生成快照清理 SQL"}</Button>
      <TableSnapshots name={name} en={en} onInsert={onInsert} />
    </> },
  ]} />;
}
type Generate = "SELECT" | "INSERT" | "UPDATE" | "DELETE" | "MERGE" | "DDL";
const generated: Generate[] = ["SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "DDL"];
const icons = { catalog: DatabaseOutlined, namespace: FolderOutlined, table: TableOutlined, view: EyeOutlined };
const key = (node: CatalogNode) => node.kind + ":" + node.name;
const branch = (node: CatalogNode) => node.kind === "catalog" || node.kind === "namespace";
const quote = (identifier: string) => "`" + identifier.replaceAll("`", "``") + "`";
export const quoteRelation = (name: string) => name.split(".").map(quote).join(".");
const sqlLiteral = (text: string) => "'" + text.replaceAll("\\", "\\\\").replaceAll("'", "\\'") + "'";
function maintenanceCall(name: string, action: string, options: string, named = false) {
  const [catalog, ...table] = name.split(".");
  return `CALL ${quote(catalog)}.system.${action}(${named ? "table => " : ""}${sqlLiteral(table.map(quote).join("."))}${options});`;
}
const maintenance = ["rewrite_data_files", "rewrite_manifests", "expire_snapshots", "remove_orphan_files", "snapshots", "files", "partitions"] as const;
type Maintenance = (typeof maintenance)[number];
export function icebergMaintenanceSQL(name: string, action: Maintenance) {
  if (action === "snapshots" || action === "files" || action === "partitions") {
    return `SELECT * FROM ${quoteRelation(name + "." + action)} LIMIT 100;`;
  }
  const options = action === "remove_orphan_files" ? ", dry_run => true" :
    action === "expire_snapshots" ? ", older_than => current_timestamp() - INTERVAL 7 DAYS, retain_last => 2" : "";
  return maintenanceCall(name, action, options, true);
}
export const SQL_RELATION_DRAG_TYPE = "application/x-spark-console-relation";

function schemaFields(data: Metadata) {
  const id = data["current-schema-id"] ?? data.versions?.find((v) => v["version-id"] === data["current-version-id"])?.["schema-id"];
  return data.schemas?.find((schema) => schema["schema-id"] === id)?.fields ?? [];
}

function template(kind: Generate, name: string, fields: Schema["fields"]) {
  const relation = quoteRelation(name);
  const columns = fields.map((field) => quote(field.name));
  const first = columns[0];
  switch (kind) {
    case "SELECT": return `SELECT ${columns.join(", ") || "*"}\nFROM ${relation}\nLIMIT 100;`;
    case "INSERT": return `INSERT INTO ${relation} (${columns.join(", ")})\nVALUES (${columns.map(() => "NULL").join(", ")});`;
    case "UPDATE": return `UPDATE ${relation}\nSET ${first} = ${first}\nWHERE FALSE;`;
    case "DELETE": return `DELETE FROM ${relation}\nWHERE FALSE;`;
    case "MERGE": return `MERGE INTO ${relation} AS target\nUSING (SELECT ${columns.join(", ")} FROM ${relation} WHERE FALSE) AS source\n` +
      `ON target.${first} = source.${first}\nWHEN MATCHED THEN UPDATE SET ${first} = source.${first}\n` +
      `WHEN NOT MATCHED THEN INSERT (${columns.join(", ")})\nVALUES (${columns.map((column) => "source." + column).join(", ")});`;
    case "DDL": return `SHOW CREATE TABLE ${relation};`;
  }
}

function loadMetadata(node: CatalogNode, signal?: AbortSignal) {
  return sqlRequest<Metadata>(`/${node.kind}?` + new URLSearchParams({ name: node.name }), { signal });
}

const widthKey = "spark-console-sql-catalog-width";
const clampWidth = (width: number) => Math.max(210, Math.min(560, width));

export function useSqlCatalogWidth() {
  const [width, setWidth] = useState(() => clampWidth(Number(localStorage.getItem(widthKey)) || 260));
  useEffect(() => { localStorage.setItem(widthKey, String(width)); }, [width]);
  return [width, setWidth] as const;
}

export default function SqlCatalog({ en, catalogName, width, resize, changed, onInsert, onCatalogItems, onColumns }: {
  en: boolean;
  catalogName: string;
  width: number;
  resize: (width: number) => void;
  changed?: { name: string } | { branches: string[] };
  onInsert: (text: string) => void;
  onCatalogItems?: (nodes: CatalogNode[]) => void;
  onColumns?: (columns: string[]) => void;
}) {
  const { message } = App.useApp();
  const catalog = useMemo<CatalogNode>(() => ({ name: catalogName, kind: "catalog" }), [catalogName]);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set([key(catalog)]));
  const [children, setChildren] = useState<Record<string, CatalogNode[]>>({});
  const [loading, setLoading] = useState<Set<string>>(() => new Set());
  const [selected, setSelected] = useState<CatalogNode>();
  const [metadata, setMetadata] = useState<Metadata>();
  const [metadataVersion, refreshMetadata] = useState(0);
  const [contextMenu, setContextMenu] = useState<string>();
  const [search, setSearch] = useState("");
  const [inspect, setInspect] = useState(false);
  const pending = useRef(new Map<string, AbortController>());
  const drag = useRef<{ x: number; width: number }>();
  const labels = { catalog: en ? "Catalog" : "目录", namespace: en ? "Namespace" : "命名空间",
    table: en ? "Table" : "表", view: en ? "View" : "视图" };
  const error = useCallback((cause: unknown) => {
    void message.error(cause instanceof Error ? cause.message : String(cause));
  }, [message]);
  const load = useCallback(async (node: CatalogNode) => {
    const id = key(node);
    pending.current.get(id)?.abort();
    const controller = new AbortController();
    pending.current.set(id, controller);
    setLoading((old) => new Set(old).add(id));
    const options = { signal: controller.signal };
    const parameter = new URLSearchParams({ namespace: node.name });
    const sources = [sqlRequest<string[] | null>("/namespaces" +
      (node.kind === "namespace" ? "?" + new URLSearchParams({ parent: node.name }) : ""), options)
      .then((items) => (items ?? []).map((name): CatalogNode => ({ kind: "namespace", name })))];
    if (node.kind === "namespace") {
      for (const kind of ["table", "view"] as const) {
        sources.push(sqlRequest<{ table: string }[] | null>(`/${kind}s?${parameter}`, options)
          .then((items) => (items ?? []).map(({ table }): CatalogNode => ({ kind, name: table }))));
      }
    }
    const groups = await Promise.allSettled(sources);
    if (controller.signal.aborted) return;
    pending.current.delete(id);
    setLoading((old) => {
      const next = new Set(old);
      next.delete(id);
      return next;
    });
    setChildren((old) => ({ ...old, [id]: groups.flatMap((group) => group.status === "fulfilled" ? group.value : []) }));
    for (const group of groups) if (group.status === "rejected") error(group.reason);
  }, [error]);

  useEffect(() => {
    const active = pending.current;
    void load(catalog);
    return () => { active.forEach((controller) => controller.abort()); active.clear(); };
  }, [catalog, load]);
  useEffect(() => {
    if (!changed) return;
    const branches = "branches" in changed ? changed.branches : [changed.name.slice(0, changed.name.lastIndexOf("."))];
    for (const parent of branches) {
      const node: CatalogNode = parent === catalogName ? catalog : { name: parent, kind: "namespace" };
      if (expanded.has(key(node))) void load(node);
    }
    if (selected?.name && branches.includes(selected.name.slice(0, selected.name.lastIndexOf(".")))) {
      refreshMetadata((value) => value + 1);
    }
    // React once to a completed mutation.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [changed]);
  useEffect(() => {
    setMetadata(undefined);
    if (!selected || branch(selected)) return;
    const controller = new AbortController();
    void loadMetadata(selected, controller.signal)
      .then((data) => { if (!controller.signal.aborted) setMetadata(data); })
      .catch((cause) => { if (!controller.signal.aborted) error(cause); });
    return () => controller.abort();
  }, [selected, metadataVersion, error]);
  useEffect(() => {
    onCatalogItems?.([catalog, ...Object.values(children).flat()]);
  }, [catalog, children, onCatalogItems]);
  useEffect(() => {
    onColumns?.(metadata ? schemaFields(metadata).map((field) => quote(field.name)) : []);
  }, [metadata, onColumns]);

  function open(node: CatalogNode) {
    setSelected(node);
    if (!branch(node)) return;
    const id = key(node);
    setExpanded((old) => new Set(old).add(id));
    if (!children[id] && !loading.has(id)) void load(node);
  }

  function toggle(node: CatalogNode) {
    const id = key(node);
    if (!expanded.has(id)) open(node);
    else setExpanded((old) => {
      const next = new Set(old);
      next.delete(id);
      return next;
    });
  }

  async function generate(node: CatalogNode, kind: Generate) {
    try {
      if (kind === "DDL") {
        const { sql } = await sqlRequest<{ sql: string }>(`/table/ddl?${new URLSearchParams({ name: node.name })}`);
        onInsert(sql);
        return;
      }
      const fields = schemaFields(await loadMetadata(node));
      if (!fields.length) throw new Error(en ? "Table fields unavailable" : "无法读取表字段");
      onInsert(template(kind, node.name, fields));
    } catch (cause) { error(cause); }
  }

  function renderNode(node: CatalogNode, depth: number) {
    const id = key(node);
    const Icon = icons[node.kind];
    const isBranch = branch(node);
    const match = search.trim().toLowerCase();
    if (match && node.kind !== "catalog" && !node.name.toLowerCase().includes(match) && !Object.values(children).flat().some((candidate) =>
      candidate.name.startsWith(node.name + ".") && candidate.name.toLowerCase().includes(match))) return null;
    const isOpen = expanded.has(id) || !!match;
    const shortName = node.name.split(".").at(-1);
    return <div key={id} role="treeitem" aria-expanded={isBranch ? isOpen : undefined} aria-selected={key(selected ?? catalog) === id}>
      <Dropdown trigger={["contextMenu"]} open={contextMenu === id}
        onOpenChange={(open) => setContextMenu((current) => open ? id : current === id ? undefined : current)}
        menu={{ onClick: () => setContextMenu(undefined), items: [
        { key: "open", label: en ? "Open" : "打开", onClick: () => open(node) },
        { key: "refresh", label: en ? "Refresh" : "刷新", onClick: () => {
          if (isBranch) { open(node); if (children[id] && !loading.has(id)) void load(node); }
          else { open(node); refreshMetadata((value) => value + 1); }
        } },
        ...(node.kind === "table" ? [{ key: "generate", label: en ? "Generate SQL" : "生成 SQL",
          children: generated.map((kind) => ({ key: kind, label: kind, onClick: () => void generate(node, kind) })),
        }, { key: "iceberg", label: en ? "Iceberg maintenance SQL" : "Iceberg 运维 SQL",
          children: maintenance.map((action) => ({ key: action, label: action, onClick: () => onInsert(icebergMaintenanceSQL(node.name, action)) })),
        }] : []),
      ] }}>
        <div className={`sql-catalog-row${selected && key(selected) === id ? " selected" : ""}`} style={{ "--depth": depth } as CSSProperties}>
          {isBranch ? <button className="sql-branch-toggle" aria-label={`${isOpen ? (en ? "Collapse" : "折叠") : (en ? "Expand" : "展开")} ${shortName}`}
            onClick={() => toggle(node)}><RightOutlined rotate={isOpen ? 90 : 0} /></button> : <span className="sql-branch-toggle" />}
          <button className="sql-node-name" title={node.name} onClick={() => open(node)} draggable={node.kind === "table"}
            aria-label={`${labels[node.kind]} ${node.name}`}
            onDragStart={(event) => {
              event.dataTransfer.effectAllowed = "copy";
              event.dataTransfer.setData(SQL_RELATION_DRAG_TYPE, quoteRelation(node.name));
            }}>
            <Icon aria-hidden />
            <span>{shortName}</span>
            {loading.has(id) && <Spin size="small" />}
          </button>
        </div>
      </Dropdown>
      {isBranch && isOpen && <div role="group">{children[id]?.map((item) => renderNode(item, depth + 1))}</div>}
    </div>;
  }

  function onPointerMove(event: ReactPointerEvent<HTMLDivElement>) {
    if (drag.current) resize(clampWidth(drag.current.width + event.clientX - drag.current.x));
  }

  const fields = metadata ? schemaFields(metadata) : [];
  return <Card className="sql-catalog" size="small" title={en ? "Metadata" : "元数据"}
    extra={<Button size="small" onClick={() => void load(catalog)}>{en ? "Refresh" : "刷新"}</Button>}>
    <Input allowClear className="sql-catalog-search" placeholder={en ? "Search loaded objects" : "搜索已加载对象"}
      aria-label={en ? "Search catalog" : "搜索目录"} value={search} onChange={(event) => setSearch(event.target.value)} />
    <div role="tree" aria-label={en ? `${catalogName} catalog` : `${catalogName} 目录`}>{renderNode(catalog, 0)}</div>
    {children[key(catalog)]?.length === 0 && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={en ? "No visible namespaces" : "暂无可见命名空间"} />}
    {metadata && selected && <div className="sql-schema">
      <Typography.Text ellipsis={{ tooltip: selected.name }} strong>{selected.name}</Typography.Text>
      {metadata.comment && <Typography.Paragraph type="secondary">{metadata.comment}</Typography.Paragraph>}
      {selected.kind === "table" && <Button size="small" onClick={() => setInspect(true)}>{en ? "Inspect table" : "查看表详情"}</Button>}
      {fields.map((field) => <Space className="sql-schema-field" key={field.name}>
        <Typography.Text ellipsis={{ tooltip: field.name }}>{field.name}</Typography.Text>
        <Typography.Text ellipsis={{ tooltip: true }} type="secondary">{typeof field.type === "string" ? field.type : JSON.stringify(field.type)}</Typography.Text>
      </Space>)}
    </div>}
    <Drawer title={selected?.name} open={inspect && selected?.kind === "table"} onClose={() => setInspect(false)} width={580}>
      {inspect && selected && metadata && <TableMetadata key={`${selected.name}:${metadataVersion}`} data={metadata} name={selected.name} en={en}
        onInsert={(text) => { onInsert(text); setInspect(false); }} />}
    </Drawer>
    <div className="sql-catalog-resize" role="separator" tabIndex={0} aria-orientation="vertical"
      aria-label={en ? "Resize metadata sidebar" : "调整元数据侧栏宽度"} aria-valuemin={210} aria-valuemax={560} aria-valuenow={width}
      onPointerDown={(event) => {
        drag.current = { x: event.clientX, width };
        event.currentTarget.setPointerCapture(event.pointerId);
      }} onPointerMove={onPointerMove} onLostPointerCapture={() => { drag.current = undefined; }}
      onKeyDown={(event) => {
        if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
          event.preventDefault();
          resize(clampWidth(width + (event.key === "ArrowLeft" ? -12 : 12)));
        }
      }} />
  </Card>;
}
