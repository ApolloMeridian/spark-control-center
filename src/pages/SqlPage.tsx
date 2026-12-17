import {ResultGrid} from "../components/ResultGrid";
import {useInRouterContext, useLocation, useNavigate} from "react-router-dom";
import {useUnsaved} from '../unsaved';
import {
  Alert, App, AutoComplete, Button, Card, Checkbox, Collapse, Drawer, Empty, Input, Modal, Popconfirm, Select, Space, Table, Tabs,
  Tag, Tooltip, Typography,
} from "antd";
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";
import { useAuth } from "../auth";
import SqlCatalog, { icebergMaintenanceSQL, quoteRelation, sqlRequest as request, SqlRequestError, useSqlCatalogWidth } from "../components/SqlCatalog";
import type { CatalogNode } from "../components/SqlCatalog";
import type { SqlEditorHandle } from "../components/SqlEditor";
import { useI18n } from "../i18n";
import { hasPermission } from "../permissions";
import { apiUrl } from "../runtimeConfig";
import { formatTimestamp } from "../utils";
import "./SqlPage.css";

interface Grant {
  userId: string;
  table: string;
  tableUuid: string;
  scope: "catalog" | "namespace" | "table" | "view";
  actions: string[];
}

interface Query {
  cost?: {
    samples: number;
    seconds: number;
    coreSeconds: number;
    gibSeconds: number;
    maxExecutors: number;
  };
  finishedAt?: string;
  timings?: {
    sessionMs: number;
    reused: boolean;
    engineMs: number;
    resultMs: number;
  };
  id: string;
  state:
    | "queued"
    | "running"
    | "succeeded"
    | "failed"
    | "cancelled"
    | "interrupted";
  tables: string[] | null;
  columns: { columnName: string; dataType: string }[] | null;
  rowCount: number;
  pages: number;
  truncated: boolean;
  message?: string;
  createdAt: string;
  expiresAt?: string;
  resultState?: "none" | "available" | "expired" | "unavailable";
  writeTable?: string;
  ordinal: number;
  steps?: Query[];
  refreshBranches?: string[];
  operationId?: string;
  actorName?: string;
  statementPreview?: string;
  statementType?: string;
  operationName?: string;
  targetResources?: string[];
  statementCount?: number;
  startedAt?: string;
  durationMs?: number;
  errorClass?: string;
  errorSummary?: string;
  driverLog?: string;
  safetyDefaults?: string[];
}

const SqlEditor = lazy(() => import("../components/SqlEditor"));
type GrantsInfo = { grants: Grant[]; users: { id: string; name: string; tenant: string }[]; catalogAdmin?: boolean };
const privilegeLabels = {
  read: ["SELECT", "读取数据"], write: ["Append rows", "追加数据"],
  overwrite: ["Overwrite", "覆盖数据"], update: ["Update rows", "更新行"],
  deleteRows: ["Delete rows", "删除行"], merge: ["Merge rows", "合并数据"],
  create: ["Create", "创建"], delete: ["Delete", "删除"],
  purge: ["Drop and purge", "删除表及底层数据"],
  metadataRead: ["Read metadata", "读取元数据"], metadataWrite: ["Edit metadata", "修改元数据"],
  rewriteDataFiles: ["Compact data files", "压缩数据文件"],
  rewriteManifests: ["Rewrite manifests", "重写清单"],
  expireSnapshots: ["Expire snapshots", "清理过期快照"],
  previewOrphanFiles: ["Preview orphan files", "预览孤儿文件"],
  deleteOrphanFiles: ["Delete orphan files", "删除孤儿文件"],
  snapshotRead: ["Read historical snapshots", "读取历史快照"],
  referenceManage: ["Manage branches and tags", "管理分支和标签"],
  snapshotManage: ["Restore or advance snapshots", "恢复或推进快照"],
  branchWrite: ["Write to branches", "写入分支"],
} as const;
const levels = Object.keys(privilegeLabels) as (keyof typeof privilegeLabels)[];
const grantPresets = {
  reader: ["read", "metadataRead", "snapshotRead"],
  editor: ["write", "overwrite", "update", "deleteRows", "merge", "create", "branchWrite"],
  maintainer: ["metadataWrite", "rewriteDataFiles", "rewriteManifests", "expireSnapshots", "previewOrphanFiles", "referenceManage", "snapshotManage"],
  owner: ["delete", "purge", "deleteOrphanFiles"],
};
const presetLabels = {
  reader: ["Reader", "只读分析"], editor: ["Editor", "数据读写"],
  maintainer: ["Maintainer", "表运维治理"], owner: ["Owner", "目录全权管理"],
};
type Preset = keyof typeof grantPresets;
const availablePrivilege = (scope: Grant["scope"], action: string) =>
  ((scope !== "table" && scope !== "view") || action !== "create") &&
  (scope !== "view" || ["read", "delete", "metadataRead", "metadataWrite"].includes(action));
const active = (query?: Query) => query?.state === "queued" || query?.state === "running";
const riskLabels = {
  overwrite: ["Overwrite table data", "覆盖表数据"],
  "update-all": ["Update every row", "更新全部行"],
  "delete-all": ["Delete every row", "删除全部行"],
  drop: ["Drop catalog object", "删除目录对象"],
  purge: ["Drop table and purge its data", "删除表及底层数据"],
  "snapshot-change": ["Change the active snapshot", "变更当前快照"],
  expire: ["Expire snapshots", "清理过期快照"],
  "orphan-clean": ["Delete orphan files", "删除孤儿文件"],
  "drop-ref": ["Drop a branch or tag", "删除分支或标签"],
  "format-upgrade": ["Upgrade Iceberg format", "升级 Iceberg 表格式"],
  "replace-table": ["Replace existing table", "替换现有表"],
} as const;
type SqlRisk = { kind: keyof typeof riskLabels; resource: string; statement: number };
type SqlSubmission = {
  worksheetId?: string;
  worksheetRevision?: string;
  sql: string;
  requestId: string;
  acknowledgedRisks?: string[];
};
function confirmationRisks(error: unknown): SqlRisk[] | undefined {
  if (!(error instanceof SqlRequestError) || error.status !== 409 || error.payload.code !== "SQL_RISK_CONFIRMATION_REQUIRED") return;
  const risks = error.payload.risks;
  if (Array.isArray(risks) && risks.length && risks.every((risk) => risk && Object.hasOwn(riskLabels, risk.kind) &&
    typeof risk.resource === "string" && Number.isInteger(risk.statement) && risk.statement > 0)) return risks;
}

const jsonBody = (method: string, body: object): RequestInit => ({
  method,
  headers: { "Content-Type": "application/json","X-Requested-With":"SparkControlCenter" },
  body: JSON.stringify(body),
});


const duration = (milliseconds: number) => milliseconds < 1000 ? `${milliseconds} ms` : `${(milliseconds / 1000).toFixed(1)} s`;
const types = ["SELECT", "DDL", "DML", "SESSION", "METADATA", "MAINTENANCE", "SCRIPT"];
const typeColors: Record<string, string> = {
  SELECT: "blue", DDL: "purple", DML: "orange", SESSION: "gold", METADATA: "lime", MAINTENANCE: "cyan", SCRIPT: "geekblue",
};
type Worksheet = { id: string; name: string; sql: string; queryId?: string; revision?: string };
const firstSheet: Worksheet = {
  id: newId(),
  name: "SQL 1",
  sql: "SELECT 1 AS result",
};
type SavedScript = {
  version: number;
  id: string;
  name: string;
  sql: string;
  updatedAt: string;
};

function newId() {
  if (crypto.randomUUID) return crypto.randomUUID();
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join("-");
}

async function copySql(text: string) {
  if (navigator.clipboard?.writeText) {
    try { await navigator.clipboard.writeText(text); return; } catch { /* Use the browser's selection API. */ }
  }
  const previousFocus = document.activeElement;
  const field = document.createElement("textarea");
  field.value = text;
  field.readOnly = true;
  field.style.cssText = "position:fixed;opacity:0;pointer-events:none";
  document.body.appendChild(field);
  try {
    field.select();
    if (!document.execCommand?.("copy")) throw new Error("Cannot copy to clipboard");
  } finally {
    field.remove();
    if (previousFocus instanceof HTMLElement) previousFocus.focus();
  }
}
const exampleTable = "polaris.namespace.table_name";
const scriptTemplates = [
  { label: ["Compact data files", "合并小文件"], sql: icebergMaintenanceSQL(exampleTable, "rewrite_data_files") },
  { label: ["Expire snapshots", "清理过期快照"], sql: icebergMaintenanceSQL(exampleTable, "expire_snapshots") },
  { label: ["Preview orphan files", "预览孤儿文件"], sql: icebergMaintenanceSQL(exampleTable, "remove_orphan_files") },
  { label: ["Inspect table metadata", "巡检元数据"], sql: icebergMaintenanceSQL(exampleTable, "files") },
  { label: ["Read historical snapshot", "读取历史快照"], sql: `SELECT * FROM ${quoteRelation(exampleTable)} VERSION AS OF 'baseline' LIMIT 100;` },
  { label: ["Upgrade to Iceberg v3", "升级到 Iceberg v3"], sql: `ALTER TABLE ${quoteRelation(exampleTable)} SET TBLPROPERTIES ('format-version' = '3');` },
];

function drafts(key: string): Worksheet[] {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(key) ?? "null");
    if (
      Array.isArray(saved) &&
      saved.length &&
      saved.length <= 12 &&
      saved.every(
        (sheet) =>
          typeof sheet?.id === "string" &&
          typeof sheet?.name === "string" &&
          typeof sheet?.sql === "string",
      )
    ) {
      return saved.map((sheet) => ({
        ...sheet,
        id: /^[a-f0-9-]{36}$/.test(sheet.id) ? sheet.id : newId(),
      }));
    }
  } catch {
    /* The editor also works without browser storage. */
  }
  return [{ ...firstSheet, id: newId() }];
}

function HistoryStatement({ id, en, onLoad }: { id: string; en: boolean; onLoad?: (sql: string) => void }) {
  const [text, setText] = useState<string>();
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void request<{ sql: string }>(`/queries/${id}/statement`, { signal: controller.signal })
      .then((data) => { if (!controller.signal.aborted) setText(data.sql); })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [id, attempt]);
  if (failed) return <Button onClick={() => { setFailed(false); setAttempt(attempt + 1); }}>{en ? "Retry loading SQL" : "重试加载 SQL"}</Button>;
  if (text === undefined) return <Typography.Text type="secondary">{en ? "Loading SQL…" : "正在加载 SQL…"}</Typography.Text>;
  return text ? <><Typography.Text copyable={{ text }}>
    {onLoad && <Button type="link" size="small" onClick={() => onLoad(text)}>{en ? "Load into editor" : "载入编辑器"}</Button>}
  </Typography.Text><pre className="sql-history-text">{text}</pre></> :
    <Typography.Text type="secondary">{en ? "SQL text was not saved" : "未保存 SQL 文本"}</Typography.Text>;
}

function QueryDiagnostics({ item, en, onLogView, visible }: { item: Query; en: boolean; onLogView: (id: string) => void; visible: boolean }) {
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [open, setOpen] = useState(item.state === "failed");
  const log = item.driverLog ?? "";
  const running = item.state === "running" && !!item.operationId;
  const warning = item.state === "cancelled" || item.state === "interrupted";
  useEffect(() => {
    if (item.state === "failed") setOpen(true);
  }, [item.state]);
  useEffect(() => {
    if (!open || !running || !visible) return;
    onLogView(item.id);
    return () => onLogView("");
  }, [item.id, onLogView, open, running, visible]);
  const excerpt = errorsOnly ? log.split("\n").filter((line) => /error|warn|exception|caused by/i.test(line)).join("\n") : log;
  return <>
    {(item.errorSummary || item.message) && (item.state === "failed" || warning) && <Alert type={warning ? "warning" : "error"} showIcon
      message={<Space wrap>{item.errorClass && <Tag color={warning ? "gold" : "red"}>{item.errorClass}</Tag>}{item.errorSummary || item.message}</Space>} />}
    {(log || running) && <Collapse size="small" activeKey={open ? ["operation"] : []}
      onChange={(keys) => setOpen(keys.includes("operation"))} items={[{
      key: "operation", label: en ? "Spark operation log" : "Spark 操作日志",
      children: <Space direction="vertical" className="sql-full-width">
        <Space wrap>
          <Checkbox checked={errorsOnly} onChange={(event) => setErrorsOnly(event.target.checked)}>ERROR / WARN</Checkbox>
          <Typography.Text copyable={{ text: excerpt }}>{en ? "Copy log" : "复制日志"}</Typography.Text>
        </Space>
        <pre className="sql-operation-log">{excerpt || (running && !log
          ? en ? "Waiting for Spark operation logs…" : "正在等待 Spark 操作日志…"
          : en ? "No matching lines" : "没有匹配的日志")}</pre>
      </Space>,
    }]} />}
  </>;
}

export default function SqlPage() {
  const { session } = useAuth();
  const key = session
    ? `spark-console:sql-worksheets:${session.tenantId}:${session.id}`
    : "";
  return useInRouterContext() ? (
    <RoutedWorkbench key={key} draftKey={key} />
  ) : (
    <SqlWorkbench key={key} draftKey={key} />
  );
}
function RoutedWorkbench({ draftKey }: { draftKey: string }) {
  const location = useLocation();
  const navigate = useNavigate();
  const [initial] = useState(
    () =>
      location.state as {
        file?: string;
        sql?: string;
        queryId?: string;
      } | null,
  );
  useEffect(() => {
    if (initial) navigate(location.pathname, { replace: true, state: null });
  }, []);
  return <SqlWorkbench draftKey={draftKey} initial={initial} />;
}

function SqlWorkbench({ draftKey, initial }: { draftKey: string; initial?:{file?:string;sql?:string;queryId?:string}|null }) {
  const { locale } = useI18n();
  const en = locale === "en-US";
  const {message,modal}=App.useApp();
  const { session } = useAuth();
  const manager = hasPermission(session, "sqlManage");
  const [draftFailure,setDraftFailure]=useState(false);
 useUnsaved(draftFailure)
 const [pollError,setPollError]=useState('');
 const [retryCount,retry]=useState(0);
 const [sheets, setSheets] = useState<Worksheet[]>(() => {
   const saved = draftKey ? drafts(draftKey) : [firstSheet];
   if (initial && (initial.queryId || initial.sql) && saved.length < 12)
     return [
       {
         id: newId(),
         name: initial.file || (en ? "Workflow query" : "工作流查询"),
         sql: initial.sql || "",
         queryId: initial.queryId,
       },
       ...saved,
     ];
   return saved;
 });
 useEffect(() => {
   if (
     initial &&
     sheets.length === 12 &&
     (sheets[0].queryId !== initial.queryId ||
       sheets[0].sql !== (initial.sql || ""))
   )
     message.warning(
       en ? "Close a worksheet and try again" : "请关闭工作表后重试",
     );
 }, []);
  const [sheetId, setSheetId] = useState(() => sheets[0].id);
  const worksheet = sheets.find((sheet) => sheet.id === sheetId) ?? sheets[0];
  const sql = worksheet.sql;
  const setSql = (text: string) => setSheets((current) => current.map((sheet) => sheet.id === worksheet.id ? { ...sheet, sql: text } : sheet));
  const addSheet = (text = "", name?: string) => {
    if (sheets.length >= 12) {
      void message.warning(en ? "Close a worksheet before opening another." : "请先关闭一个工作表。");
      return;
    }
    const id = newId();
    setSheets((current) => [...current, { id, name: name ?? `SQL ${current.length + 1}`, sql: text }]);
    setSheetId(id);
  };
  useEffect(() => {
    if (!draftKey) return;
    try { localStorage.setItem(draftKey, JSON.stringify(sheets));setDraftFailure(false); } catch { setDraftFailure(true); }
  }, [draftKey, sheets]);
  const editor = useRef<SqlEditorHandle>(null);
  const [tab, setTab] = useState("result");
  const logView = useRef("");
  const watchOperationLog = useCallback((id: string) => { logView.current = id; }, []);
  const insertGenerated = (text: string) => {
    addSheet(text);
    setTab("result");
  };
  const [catalogWidth, setCatalogWidth] = useSqlCatalogWidth();
  const [changed, setChanged] = useState<{ name: string } | { branches: string[] }>();
  const queryID = worksheet.queryId ?? "";
  const setQueryID = (id: string) => setSheets((current) => current.map((sheet) => sheet.id === worksheet.id ? { ...sheet, queryId: id } : sheet));
  const [query, setQuery] = useState<Query>();
  const [stepID, selectStep] = useState("");
  const [stepResult, setStepResult] = useState<Query>();
  const [history, setHistory] = useState<Query[]>([]);
  const [historyPage, setHistoryPage] = useState(1);
  const [historyTotal, setHistoryTotal] = useState(0);
  const [historySize, setHistorySize] = useState(20);
  const [historyQ, setHistoryQ] = useState("");
  const [historyStates, setHistoryStates] = useState<string[]>([]);
  const [historyType, setHistoryType] = useState("");
  const [historyWindow, setHistoryWindow] = useState(0);
  const [historyScope, setHistoryScope] = useState("mine");
  const [refreshHistory, setRefreshHistory] = useState(0);
  const [historyBusy, setHistoryBusy] = useState(false);
  const [now, setNow] = useState(Date.now);
  const [page, setPage] = useState(1);
  const [rows, setRows] = useState<unknown[][]>([]);
  const [loading, setLoading] = useState(false);
  const [confirmation, confirm] = useState<{ submission: SqlSubmission; risks: SqlRisk[] }>();
  const [grants, setGrants] = useState<GrantsInfo>({ grants: [], users: [] });
  const [grantUser, setGrantUser] = useState<string>();
  const [grantTable, setGrantTable] = useState("");
  const [grantScope, setGrantScope] = useState<Grant["scope"]>("table");
  const [grantActions, setGrantActions] = useState<string[]>(["read", "metadataRead"]);
  const [grantPreset, setGrantPreset] = useState<Preset>("reader");
  const [pinUUID, setPinUUID] = useState(false);
  const [catalogItems, setCatalogItems] = useState<CatalogNode[]>([]);
  const [catalogColumns, setCatalogColumns] = useState<string[]>([]);
  const [catalogName, setCatalogName] = useState("polaris");
  useEffect(() => {
    const controller = new AbortController();
    void request<{ name: string }>("/catalog", { signal: controller.signal }).then(({ name }) => {
      if (!controller.signal.aborted && typeof name === "string" && /^[a-z_][a-z0-9_]{0,127}$/.test(name)) setCatalogName(name);
    }).catch(() => { /* Older gateways use the default catalog name. */ });
    return () => controller.abort();
  }, []);
  const [library, setLibrary] = useState(false);
  const [savedScripts, setSavedScripts] = useState<SavedScript[]>([]);
  const [versions,setVersions]=useState<SavedScript[]>([]);
  const [scriptName, setScriptName] = useState("");
  const notify = useCallback((error: unknown) => {
    void message.error(error instanceof Error ? error.message : String(error));
  }, [message]);
  const refreshGrants = useCallback(async () => {
    setGrants(await request<GrantsInfo>("/grants"));
  }, []);
  const refreshScripts = useCallback(async () => {
    setSavedScripts(await request<SavedScript[]>("/scripts"));
  }, []);
  useEffect(() => {
    if (library) void refreshScripts().catch(notify);
  }, [library, refreshScripts, notify]);
  useEffect(() => {
    if (tab === "grants" && manager) void refreshGrants().catch(notify);
  }, [tab, manager, notify, refreshGrants]);
  useEffect(() => {
    if (tab !== "history") return;
    const controller = new AbortController();
    setHistoryBusy(true);
    const params = new URLSearchParams({ page: String(historyPage), pageSize: String(historySize), scope: historyScope });
    if (historyQ) params.set("q", historyQ);
    if (historyStates.length) params.set("state", historyStates.join(","));
    if (historyType) params.set("type", historyType);
    if (historyWindow) params.set("from", new Date(Date.now() - historyWindow * 3600_000).toISOString());
    void request<{ queries: Query[]; total: number }>(`/queries?${params}`, { signal: controller.signal })
      .then((data) => {
        if (controller.signal.aborted) return;
        setHistory(data.queries);
        setHistoryTotal(data.total ?? data.queries.length);
      })
      .catch((error) => { if (!controller.signal.aborted) notify(error); })
      .finally(() => { if (!controller.signal.aborted) setHistoryBusy(false); });
    return () => controller.abort();
  }, [tab, historyPage, historySize, historyScope, historyQ, historyStates, historyType, historyWindow, refreshHistory, notify]);
  useEffect(() => {
    const deadlines = [query, stepResult, ...history].flatMap((item) => item?.resultState === "available" && item.expiresAt ? [Date.parse(item.expiresAt)] : []);
    const next = Math.min(...deadlines.filter((deadline) => deadline > now));
    if (!Number.isFinite(next)) return;
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, Math.min(next - Date.now(), 2_000_000_000)));
    return () => window.clearTimeout(timer);
  }, [query, stepResult, history, now]);
  useEffect(() => {
    setQuery(undefined);
    selectStep("");
    setStepResult(undefined);
    setPage(1);
    setRows([]);
    setPollError('');
    if (!queryID) return;
    let failures=0;
    const controller = new AbortController();
    const refreshed = new Set<string>();
    let timer: number;
    async function poll() {
      try {
        const next = await request<Query>("/queries/" + queryID + (logView.current === queryID ? "?logs=1" : ""), { signal: controller.signal });
        if (controller.signal.aborted) return;
        failures=0;setPollError("");setQuery(next);
        const branches = [next, ...(next.steps ?? [])].flatMap((item) => {
          if (!item.refreshBranches?.length || refreshed.has(item.id)) return [];
          refreshed.add(item.id);
          return item.refreshBranches;
        });
        if (branches.length) setChanged({ branches: [...new Set(branches)] });
        if (active(next)) timer=window.setTimeout(resume,1000);
        else setRefreshHistory((value) => value + 1);
      } catch (error) {
        if(controller.signal.aborted)return;
        setPollError(error instanceof Error?error.message:String(error));
        if(error instanceof SqlRequestError&&error.status<500&&![408,429].includes(error.status))return;
        timer=window.setTimeout(resume,[2000,5000,10000][Math.min(2,failures++)])
      }
    }
    function resume(){waiting=document.hidden;if(!waiting&&!controller.signal.aborted)void poll()}
    const visible=()=>{if(!document.hidden&&waiting){window.clearTimeout(timer);resume()}};
    let waiting=false;
    document.addEventListener('visibilitychange',visible)
    resume();
    return () => { controller.abort();window.clearTimeout(timer);document.removeEventListener('visibilitychange',visible) };
  }, [queryID, notify,retryCount]);
  useEffect(() => {
    if (!active(query)) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [query?.state]);
  const runningStep = query?.steps?.find((item) => active(item));
  useEffect(() => {
    if (!query?.steps?.length || active(query) || stepID) return;
    const step = query.steps.find((item) => ["failed", "cancelled", "interrupted"].includes(item.state)) ??
      [...query.steps].reverse().find((item) => item.resultState === "available" || item.resultState === "expired") ??
      query.steps.at(-1);
    if (step) selectStep(step.id);
  }, [query, stepID]);
  const selectedStep = query?.steps?.find((item) => item.id === (stepID || runningStep?.id));
  const selectedStepID = selectedStep?.id;
  const selectedStepState = selectedStep?.state;
  useEffect(() => {
    setPage(1);
    setStepResult(undefined);
    if (!selectedStepID) return;
    const controller = new AbortController();
    let timer: number;
    async function pollStep() {
      if (logView.current === selectedStepID || (selectedStepState !== "running" && selectedStepState !== "queued")) {
        try {
          const data = await request<Query>("/queries/" + selectedStepID + (logView.current === selectedStepID ? "?logs=1" : ""),
            { signal: controller.signal });
          if (controller.signal.aborted) return;
          setStepResult(data);
        } catch (error) {
          if (!controller.signal.aborted) notify(error);
        }
      }
      if (!controller.signal.aborted && selectedStepState === "running") timer = window.setTimeout(() => void pollStep(), 2000);
    }
    void pollStep();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [selectedStepID, selectedStepState, notify]);
  const displayed = selectedStep ? stepResult?.id === selectedStep.id ? stepResult : selectedStep : query;
  const expired = (item: Query) => item.resultState === "expired" ||
    (item.resultState === "available" && !!item.expiresAt && Date.parse(item.expiresAt) <= now);
  const expiredLabel = en ? "Result expired" : "结果已过期";
  const queryExpired = !!displayed && expired(displayed);
  const resultId = displayed?.id;
  const pages = queryExpired ? 0 : displayed?.pages ?? 0;
  const [expandedID, expand] = useState("");
  const [progress, report] = useState(0);
  const whole = !!resultId && expandedID === resultId && pages > 1;
  useEffect(() => {
    expand("");
    setPage(1);
  }, [resultId]);
  useEffect(() => {
    setRows([]);report(0);
    if (!resultId || !pages || page > pages) return;
    const controller = new AbortController();
    async function load() {
      const collected: unknown[][] = [];
      let budget = 16 * 1024 * 1024;
      for (let i = whole ? 1 : page; i <= (whole ? pages : page); i++) {
        const data = await request<{ rows: unknown[][] }>(
          "/queries/" + resultId + "/pages/" + i,
          { signal: controller.signal },
        );
        if (controller.signal.aborted) return;
        if (whole) {
          budget -= new TextEncoder().encode(JSON.stringify(data.rows)).length;
          if (budget < 0 || collected.length + data.rows.length > 10000)
            throw new Error(
              en
                ? "Result too large for local analysis"
                : "超出本地分析上限，请分页查看",
            );
          report(i);
        }
        collected.push(...data.rows);
      }
      report(0);
      setRows(collected);
    }
    void load().catch((error) => {
      if (!controller.signal.aborted) {
        report(0);
        expand("");
        notify(error);
      }
    });
    return () => controller.abort();
  }, [pages,page,resultId,notify,whole,en]);

  async function submit(confirmed?: SqlSubmission) {
    if (loading || active(query) || (confirmation && !confirmed)) return;
    const submission = confirmed ?? {
      worksheetId: worksheet.id,
      worksheetRevision: worksheet.revision ?? "",
      sql: editor.current?.executionText() ?? sql,
      requestId: newId(),
    };
    if (!submission.sql.trim()) return;
    setLoading(true);
    try {
      const next = await request<{ id: string }>("/queries", jsonBody("POST", submission));
      confirm(undefined);
      setSheets((current) =>
        current.map((sheet) =>
          sheet.id === submission.worksheetId
            ? { ...sheet, queryId: next.id, revision: next.id }
            : sheet,
        ),
      );
      setRefreshHistory((value) => value + 1);
      setTab("result");
    } catch (error) {
      const risks = confirmationRisks(error);
      if (risks) confirm({ submission, risks });
      else {
        confirm(undefined);
        if (error instanceof SqlRequestError && error.payload.code === "SQL_WORKSHEET_CHANGED") {
          message.warning(en
            ? "Session expired or changed. Reset the session, then restore your namespace and temporary views before running again."
            : "会话已过期或发生变化。请重置会话，重新设置命名空间并重建临时视图后再执行。");
          return;
        }
        if (error instanceof SqlRequestError && error.status === 400) {
          const detail = error.payload.error as { class?: string; line?: number; column?: number } | undefined;
          if (detail?.class === "PARSE_SYNTAX_ERROR" && Number.isInteger(detail.line) && Number.isInteger(detail.column) && detail.line! > 0 && detail.column! > 0) {
            editor.current?.showSyntaxError(detail.line!, detail.column!, error.message);
          }
        }
        notify(error);
      }
    } finally {
      setLoading(false);
    }
  }
  async function updateGrant(method: "PUT" | "DELETE", userId: string, scope: Grant["scope"], table: string, actions: string[]) {
    try {
      await request("/grants", jsonBody(method, { userId, scope, table, actions, pinUuid: method === "PUT" && pinUUID }));
      await refreshGrants();
    } catch (error) { notify(error); }
  }
  const stateLabels = {
    queued: en ? "Queued" : "排队中", running: en ? "Running" : "执行中",
    succeeded: en ? "Succeeded" : "成功", failed: en ? "Failed" : "失败",
    cancelled: en ? "Cancelled" : "已取消", interrupted: en ? "Interrupted" : "已中断",
  };
  const stateTag = (item: Query) => <Tag color={item.state === "succeeded" ? "green" : item.state === "failed" ? "red" : active(item) ? "blue" : "default"}>{stateLabels[item.state]}</Tag>;
  const tableLabel = en ? "Table" : "表";
  const selectPreset = (preset: Preset, scope: Grant["scope"]) => {
    const order = Object.keys(grantPresets) as Preset[];
    return order.slice(0, order.indexOf(preset) + 1).flatMap((level) => grantPresets[level]).filter((action) => availablePrivilege(scope, action));
  };
  const result = query ? (
    <Space direction="vertical" className="sql-full-width">
      <Space wrap>
        {stateTag(query)}
        {active(query) && (
          <Typography.Text type="secondary">
            {query.startedAt &&
              `${en ? "Elapsed" : "已运行"} ${duration(Math.max(0, now - Date.parse(query.startedAt)))}`}
            {runningStep &&
              ` · ${en ? "Step" : "步骤"} ${runningStep.ordinal} / ${query.statementCount}`}
          </Typography.Text>
        )}
        {query.state === "running" && (
          <Tag>
            {(runningStep?.operationId ?? query.operationId)
              ? en
                ? "Submitted to Spark"
                : "已下发至 Spark"
              : en
                ? "Preparing engine session"
                : "正在准备引擎会话"}
          </Tag>
        )}
        {(runningStep?.operationId ?? displayed?.operationId) && (
          <Typography.Text code copyable>
            {runningStep?.operationId ?? displayed?.operationId}
          </Typography.Text>
        )}
      </Space>
      {!!query.steps?.length && (
        <Tabs
          size="small"
          activeKey={selectedStepID ?? ""}
          onChange={selectStep}
          items={query.steps.map((step) => ({
            key: step.id,
            label: (
              <Tooltip title={step.statementPreview}>
                <Space>
                  {en ? `Statement ${step.ordinal}` : `语句 ${step.ordinal}`}
                  {step.operationName && (
                    <Typography.Text type="secondary">
                      {step.operationName}
                    </Typography.Text>
                  )}
                  {step.durationMs !== undefined && (
                    <Typography.Text type="secondary">
                      {duration(step.durationMs)}
                    </Typography.Text>
                  )}
                  {!!step.rowCount && (
                    <Typography.Text type="secondary">
                      {step.rowCount.toLocaleString(locale)}{" "}
                      {en ? "rows" : "行"}
                    </Typography.Text>
                  )}
                  {stateTag(step)}
                </Space>
              </Tooltip>
            ),
          }))}
        />
      )}
      {selectedStep && active(selectedStep) && (
        <HistoryStatement key={selectedStep.id} id={selectedStep.id} en={en} />
      )}
      {displayed?.startedAt && (
        <div className="sql-cost">
          <Space wrap>
            <span>
              {en ? "Queue" : "排队"}{" "}
              {duration(
                Math.max(
                  0,
                  Date.parse(query.startedAt || displayed.startedAt) -
                    Date.parse(query.createdAt),
                ),
              )}
            </span>
            {!!query.timings?.sessionMs && (
              <span>
                {query.timings.reused
                  ? en
                    ? "Session reuse"
                    : "复用会话"
                  : en
                    ? "Session startup"
                    : "启动会话"}{" "}
                {duration(query.timings.sessionMs)}
              </span>
            )}
            {!!displayed.timings?.engineMs && (
              <span>
                {en ? "Kyuubi execution" : "引擎执行"}{" "}
                {duration(displayed.timings.engineMs)}
              </span>
            )}
            {!!displayed.timings?.resultMs && (
              <span>
                {en ? "Save results" : "保存结果"}{" "}
                {duration(displayed.timings.resultMs)}
              </span>
            )}
            {displayed.finishedAt && (
              <span>
                {en ? "Total after queue" : "出队后总耗时"}{" "}
                {duration(query.durationMs || 0)}
              </span>
            )}
            {displayed.cost ? (
              <>
                <Tag color="blue">
                  {en ? "Shared engine requests" : "共享引擎申请量"}
                </Tag>
                <b>{displayed.cost.coreSeconds.toFixed(2)} core·s</b>
                <b>{displayed.cost.gibSeconds.toFixed(2)} GiB·s</b>
                <span>
                  {en ? "Sample coverage" : "采样覆盖"}{" "}
                  {displayed.cost.seconds.toFixed(1)}s ·{" "}
                  {en ? "Peak executors" : "Executor 峰值"}{" "}
                  {displayed.cost.maxExecutors}
                </span>
              </>
            ) : (
              displayed.finishedAt && (
                <Typography.Text type="secondary">
                  {en ? "No matching engine samples" : "无匹配的引擎样本"}
                </Typography.Text>
              )
            )}
          </Space>
        </div>
      )}
      {displayed && (
        <QueryDiagnostics
          key={displayed.id}
          item={displayed}
          en={en}
          onLogView={watchOperationLog}
          visible={tab === "result"}
        />
      )}
      <Space wrap>
        {displayed?.safetyDefaults?.map((field) => (
          <Tooltip
            key={field}
            title={
              en
                ? "Safety setting added by the SQL gateway"
                : "SQL 网关自动补充的安全参数"
            }
          >
            <Tag color="cyan">{field} =&gt; true</Tag>
          </Tooltip>
        ))}
        {!queryExpired && !!displayed?.columns?.length && (
          <Button href={apiUrl(`/v1/sql/queries/${displayed.id}/download`)}>
            {en ? "Download CSV" : "下载 CSV"}
          </Button>
        )}
        {displayed?.truncated && (
          <Tag color="gold">{en ? "Result limit reached" : "已达结果上限"}</Tag>
        )}
        {queryExpired && <Tag color="gold">{expiredLabel}</Tag>}
        {displayed?.resultState === "unavailable" && (
          <Tag color="gold">{en ? "Result unavailable" : "结果不可访问"}</Tag>
        )}
        {displayed?.state === "succeeded" &&
          (displayed.writeTable || displayed.resultState !== "none") && (
            <Typography.Text type="secondary">
              {displayed.writeTable
                ? (en ? "Rows appended to " : "已追加数据到 ") +
                  displayed.writeTable
                : `${displayed.rowCount?.toLocaleString(locale) ?? "—"} ${en ? "rows stored" : "行已保存"}`}
            </Typography.Text>
          )}
      </Space>
      {!queryExpired && !!displayed?.columns?.length && (
        <ResultGrid
          en={en}
          key={resultId}
          columns={displayed.columns.map((c) => c.columnName)}
          rows={rows}
          pageOnly={pages > 1 && !whole}
        />
      )}
      {pages > 1 &&
        displayed &&
        displayed.rowCount <= 10000 &&
        pages <= 100 && (
          <Button
            size="small"
            onClick={() => expand(whole ? "" : displayed.id)}
          >
            {whole
              ? progress
                ? (en ? "Cancel loading" : "取消加载") +
                  " " +
                  progress +
                  "/" +
                  pages
                : en
                  ? "Return to pages"
                  : "返回分页"
              : en
                ? "Filter and sort all saved rows"
                : "加载全部已保存结果进行筛选排序"}
          </Button>
        )}
      {pages > 1 && !whole && (
        <Space>
          <Button disabled={page <= 1} onClick={() => setPage(page - 1)}>
            {en ? "Previous" : "上一页"}
          </Button>
          <Select
            aria-label={en ? "Result page" : "结果页"}
            value={page}
            onChange={setPage}
            showSearch
            options={Array.from({ length: pages }, (_, index) => ({
              value: index + 1,
              label: String(index + 1),
            }))}
          />
          <Button disabled={page >= pages} onClick={() => setPage(page + 1)}>
            {en ? "Next" : "下一页"}
          </Button>
        </Space>
      )}
    </Space>
  ) : (
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={en ? "No query selected" : "尚未选择查询"}
    />
  );

  return <div className="sql-workspace">
    <Typography.Title level={2}>{en ? "SQL workspace" : "SQL 工作台"}</Typography.Title>
    <Drawer
      open={library}
      onClose={() => setLibrary(false)}
      title={en ? "SQL scripts" : "SQL 脚本"}
      width={500}
    >
      <Space direction="vertical" className="sql-full-width">
        <Space>
          <Input
            maxLength={100}
            value={scriptName}
            onChange={(event) => setScriptName(event.target.value)}
            placeholder={en ? "Script name" : "脚本名称"}
          />
          <Button
            disabled={!scriptName.trim() || !sql.trim()}
            type="primary"
            onClick={() =>
              void request(`/scripts/${newId()}`, jsonBody("PUT", { name: scriptName, sql }))
                .then(() => {
                  setScriptName("");
                  return refreshScripts();
                })
                .catch(notify)
            }
          >
            {en ? "Save worksheet" : "保存工作表"}
          </Button>
        </Space>
        <Typography.Title level={5}>{en ? "Saved scripts" : "已保存脚本"}</Typography.Title>
        {!savedScripts.length && (
          <Typography.Text type="secondary">{en ? "No saved scripts" : "暂无保存的脚本"}</Typography.Text>
        )}
        {savedScripts.map((script) => (
          <Space key={script.id} wrap>
            <Button
              type="link"
              onClick={() => {
                addSheet(script.sql, script.name);
                setLibrary(false);
              }}
            >
              {script.name} · v{script.version}
            </Button>
            <Popconfirm
              title={en ? "Save this worksheet as a new version?" : "将当前工作表保存为新版本？"}
              onConfirm={() =>
                request(
                  "/scripts/" + script.id,
                  jsonBody("PUT", { sql, name: script.name, baseVersion: script.version }),
                )
                  .then(() => {
                    setVersions([]);
                    return refreshScripts();
                  })
                  .catch(notify)
              }
            >
              <Button size="small" disabled={!sql.trim()}>
                {en ? "New version" : "新版本"}
              </Button>
            </Popconfirm>
            <Button
              size="small"
              onClick={() =>
                void request<SavedScript[]>("/scripts/" + script.id + "/versions")
                  .then(setVersions)
                  .catch(notify)
              }
            >
              {en ? "Versions" : "版本历史"}
            </Button>
            <Popconfirm
              title={en ? "Delete saved script?" : "删除已保存的脚本？"}
              onConfirm={() =>
                request(`/scripts/${script.id}`, {
                  method: "DELETE",
                  headers: { "X-Requested-With": "SparkControlCenter" },
                })
                  .then(() => {
                    setVersions([]);
                    return refreshScripts();
                  })
                  .catch(notify)
              }
            >
              <Button danger type="link">
                {en ? "Delete" : "删除"}
              </Button>
            </Popconfirm>
          </Space>
        ))}
        {versions.length > 0 && (
          <Card
            size="small"
            title={versions[0].name}
            extra={
              <Button type="text" onClick={() => setVersions([])}>
                ×
              </Button>
            }
          >
            <Collapse
              items={versions.map((v) => {
                const current = savedScripts.find((s) => s.id === v.id)?.version === v.version;
                const change = (method: string) =>
                  request("/scripts/" + v.id + "/versions/" + v.version, jsonBody(method, {}))
                    .then(() => {
                      setVersions([]);
                      return refreshScripts();
                    })
                    .catch(notify);
                return {
                  key: v.version,
                  label: (
                    <Space>
                      v{v.version} {current && <Tag color="blue">{en ? "Current" : "当前"}</Tag>}
                      {formatTimestamp(new Date(v.updatedAt))}
                    </Space>
                  ),
                  children: (
                    <>
                      <pre className="sql-versions">{v.sql}</pre>
                      <Space>
                        <Button
                          onClick={() => {
                            addSheet(v.sql, v.name + " v" + v.version);
                            setLibrary(false);
                          }}
                        >
                          {en ? "Open" : "打开"}
                        </Button>
                        <Popconfirm
                          title={en ? "Restore this version?" : "恢复此版本？"}
                          onConfirm={() => change("POST")}
                        >
                          <Button disabled={current}>{en ? "Restore" : "恢复"}</Button>
                        </Popconfirm>
                        <Popconfirm
                          title={en ? "Delete permanently?" : "永久删除此版本？"}
                          onConfirm={() => change("DELETE")}
                        >
                          <Button disabled={current} danger>
                            {en ? "Delete" : "删除"}
                          </Button>
                        </Popconfirm>
                      </Space>
                    </>
                  ),
                };
              })}
            />
            {versions.length % 20 === 0 && versions.at(-1)!.version > 1 && (
              <Button
                onClick={() =>
                  void request<SavedScript[]>(
                    "/scripts/" + versions[0].id + "/versions?before=" + versions.at(-1)!.version,
                  )
                    .then((next) =>
                      next.length
                        ? setVersions([...versions, ...next])
                        : void message.info(en ? "No more versions" : "没有更多版本"),
                    )
                    .catch(notify)
                }
              >
                {en ? "Older" : "更早版本"}
              </Button>
            )}
          </Card>
        )}
        <Typography.Title level={5}>{en ? "Maintenance templates" : "运维模板"}</Typography.Title>
        {scriptTemplates.map(({ label, sql: text }) => (
          <Button
            key={label[0]}
            onClick={() => {
              addSheet(text.replaceAll("polaris", catalogName), label[en ? 0 : 1]);
              setLibrary(false);
            }}
          >
            {label[en ? 0 : 1]}
          </Button>
        ))}
      </Space>
    </Drawer>
    <Modal open={!!confirmation} title={en ? "Confirm SQL operations" : "确认 SQL 操作"}
      okText={en ? "Run SQL" : "确认执行"} cancelText={en ? "Cancel" : "取消"}
      okButtonProps={{ danger: true }} confirmLoading={loading}
      closable={!loading} keyboard={!loading} maskClosable={false}
      onCancel={() => { if (!loading) confirm(undefined); }}
      onOk={() => {
        if (!confirmation) return;
        const acknowledgedRisks = confirmation.risks.map(({ statement, kind, resource }) => `${statement}:${kind}:${resource}`);
        void submit({ ...confirmation.submission, acknowledgedRisks });
      }}>
      <ul>{confirmation?.risks.map(({ statement, kind, resource }) => (
        <li key={`${statement}:${kind}:${resource}`}>
          {en ? `Statement ${statement}` : `语句 ${statement}`} · {riskLabels[kind][en ? 0 : 1]} <code>{resource}</code>
        </li>
      ))}</ul>
    </Modal>
    <div className="sql-panels" style={{ "--sql-catalog-width": `${catalogWidth}px` } as CSSProperties}>
      <SqlCatalog key={catalogName} en={en} catalogName={catalogName} width={catalogWidth} resize={setCatalogWidth} changed={changed} onInsert={insertGenerated}
        onCatalogItems={setCatalogItems} onColumns={setCatalogColumns} />
      <div className="sql-main">
        <Card
          size="small"
          title={en ? "Spark SQL" : "Spark SQL 查询"}
          extra={
            <Space>
              <Popconfirm
                title={
                  en
                    ? "Clear this session’s namespace and temporary views?"
                    : "清除当前工作表的命名空间和临时视图？"
                }
                onConfirm={async () => {
                  try {
                    await request("/worksheets/" + worksheet.id, jsonBody("DELETE", {}));
                    setSheets((current) =>
                      current.map((sheet) =>
                        sheet.id === worksheet.id ? { ...sheet, revision: undefined } : sheet,
                      ),
                    );
                    message.success(en ? "Session reset" : "会话已重置");
                  } catch (e) {
                    notify(e);
                  }
                }}
              >
                <Button size="small" disabled={active(query) || loading}>
                  {en ? "Reset session" : "重置会话"}
                </Button>
              </Popconfirm>
              <Button size="small" onClick={() => setLibrary(true)}>
                {en ? "Scripts" : "脚本"}
              </Button>
            </Space>
          }
        >
          <Space direction="vertical" className="sql-full-width">
            {draftFailure && (
              <Alert
                type="warning"
                message={
                  en
                    ? "Draft could not be saved in this browser. Save the script before leaving."
                    : "浏览器无法保存草稿，请在离开前保存脚本。"
                }
              />
            )}
            <Tabs
              className="sql-worksheet-tabs"
              size="small"
              type="editable-card"
              activeKey={worksheet.id}
              onChange={setSheetId}
              items={sheets.map((sheet) => ({ key: sheet.id, label: sheet.name, closable: sheets.length > 1 }))}
              onEdit={(target, action) => {
                if (action === "add") addSheet();
                else if (typeof target === "string" && sheets.length > 1) {
                  const discard = () => {
                    void request("/worksheets/" + target, jsonBody("DELETE", {})).catch(notify);
                    const remaining = sheets.filter((sheet) => sheet.id !== target);
                    setSheets(remaining);
                    if (sheetId === target) setSheetId(remaining[0].id);
                  };
                  const sheet = sheets.find((x) => x.id === target);
                  if (sheet?.sql.trim())
                    modal.confirm({
                      title: en ? "Close this worksheet and discard its draft?" : "关闭工作表并丢弃草稿？",
                      onOk: discard,
                    });
                  else discard();
                }
              }}
            />
            <Suspense fallback={<div className="sql-editor" aria-busy="true" />}>
              <SqlEditor
                key={worksheet.id}
                ref={editor}
                value={sql}
                onChange={setSql}
                onRun={() => void submit()}
                catalogName={catalogName}
                completions={[...catalogItems.map((item) => quoteRelation(item.name)), ...catalogColumns]}
              />
            </Suspense>
            <Space>
              <Button
                type="primary"
                disabled={!sql.trim() || active(query) || !!(queryID && !query && !pollError)}
                loading={loading}
                onClick={() => void submit()}
              >
                {en ? "Run query" : "运行查询"}
              </Button>
              {query && active(query) && (
                <Button
                  onClick={() => void request(`/queries/${query.id}/cancel`, jsonBody("POST", {})).catch(notify)}
                >
                  {en ? "Cancel query" : "取消查询"}
                </Button>
              )}
            </Space>
          </Space>
        </Card>
        <Card size="small">
           {pollError&&<Alert type="warning" message={en?'Query status unavailable':'暂时无法获取查询状态'} description={pollError} action={<Button onClick={()=>retry(n=>n+1)}>{en?'Reconnect':'重新连接'}</Button>}/>}
 <Tabs activeKey={tab} onChange={setTab} items={[
            { key: "result", label: en ? "Results" : "查询结果", children: result },
            { key: "history", label: en ? "History" : "查询历史", children: <>
              <Space className="sql-history-filters" wrap>
                <Input.Search allowClear placeholder={en ? "Search SQL, objects or errors" : "搜索 SQL、对象或错误"}
                  onSearch={(value) => { setHistoryQ(value); setHistoryPage(1); }} maxLength={256} />
                <Select mode="multiple" allowClear placeholder={en ? "Status" : "状态"} value={historyStates}
                  options={Object.entries(stateLabels).map(([value, label]) => ({ value, label }))}
                  onChange={(value) => { setHistoryStates(value); setHistoryPage(1); }} />
                <Select allowClear placeholder={en ? "Type" : "类型"} value={historyType || undefined}
                  options={types.map((value) => ({ value, label: value }))}
                  onChange={(value) => { setHistoryType(value ?? ""); setHistoryPage(1); }} />
                <Select allowClear placeholder={en ? "Submitted within" : "提交时间范围"} value={historyWindow || undefined}
                  options={[1, 24, 168, 720].map((value) => ({ value, label: value === 1 ? (en ? "Last hour" : "近 1 小时") : (en ? `Last ${value / 24} days` : `近 ${value / 24} 天`) }))}
                  onChange={(value) => { setHistoryWindow(value ?? 0); setHistoryPage(1); }} />
                {manager && <Select value={historyScope} onChange={(value) => { setHistoryScope(value); setHistoryPage(1); }}
                  options={[{ value: "mine", label: en ? "My queries" : "我的查询" }, { value: "tenant", label: en ? "Tenant queries" : "本租户查询" }]} />}
                <Button onClick={() => setRefreshHistory((value) => value + 1)}>{en ? "Refresh" : "刷新"}</Button>
              </Space>
              <Table rowKey="id" size="small" dataSource={history} loading={historyBusy} scroll={{ x: 1030 }}
              pagination={{ current: historyPage, pageSize: historySize, total: historyTotal, showSizeChanger: true,
                pageSizeOptions: [10, 20, 50], onChange: (next, size) => {
                  setHistoryPage(size === historySize ? next : 1);
                  setHistorySize(size);
                } }}
              expandable={{ expandedRowRender: (item) => <HistoryStatement id={item.id} en={en} onLoad={(text) => addSheet(text)} /> }}
              columns={[
                { title: "SQL", width: 310, render: (_, item) => <>
                  {item.statementType && <Tag color={typeColors[item.statementType]}>{item.statementType}{item.statementType === "SCRIPT" && ` · ${item.statementCount}`}</Tag>}
                  <Tooltip title={item.statementPreview}><code className="sql-statement-preview">{item.statementPreview || "—"}</code></Tooltip>
                </> },
                { title: en ? "Objects" : "目标对象", width: 190, render: (_, item) => {
                  const objects = item.targetResources ?? [item.writeTable, ...(item.tables ?? [])].filter((value): value is string => !!value);
                  return <Tooltip title={objects.join("\n")}><div className="sql-history-objects">{objects.slice(0, 2).map((name) => <Tag key={name}>{name}</Tag>)}
                    {objects.length > 2 && <Tag>+{objects.length - 2}</Tag>}</div></Tooltip>;
                } },
                { title: en ? "Status" : "状态", width: 180, render: (_, item) => <>{stateTag(item)}{expired(item) && <Tag color="gold">{expiredLabel}</Tag>}
                  {item.errorSummary && item.state === "failed" && <Typography.Text type="danger" className="sql-history-error"
                    ellipsis={{ tooltip: [item.errorClass, item.errorSummary].filter(Boolean).join(" · ") }}>{item.errorSummary}</Typography.Text>}</> },
                { title: en ? "Rows · duration" : "行数与耗时", width: 117, render: (_, item) => `${item.rowCount?.toLocaleString(locale)??"—"} · ${item.durationMs === undefined ? "—" : duration(item.durationMs)}` },
                { title: en ? "Submitted" : "提交时间", width: 163, render: (_, item) => <>{formatTimestamp(item.createdAt)}
                  {historyScope === "tenant" && <div>{item.actorName}</div>}</> },
                { title: en ? "Actions" : "操作", width: 160, render: (_, item) => <Space wrap size={0}>
                  <Button type="link" size="small" onClick={() => { setQueryID(item.id); setTab("result"); }}>{en ? "Open" : "打开"}</Button>
                  <Button type="link" size="small" onClick={() => void request<{ sql: string }>(`/queries/${item.id}/statement`)
                    .then(({ sql: text }) => { if (text) addSheet(text); }).catch(notify)}>{en ? "Edit SQL" : "载入"}</Button>
                  <Button type="link" size="small" onClick={() => void request<{ sql: string }>(`/queries/${item.id}/statement`)
                    .then(async ({ sql: text }) => {
                      if (!text) return;
                      await copySql(text);
                      void message.success(en ? "SQL copied" : "已复制 SQL");
                    }).catch(notify)}>{en ? "Copy" : "复制"}</Button>
                </Space> },
              ]}
              />
            </> },
            { key: "catalog", label: en ? "Catalog changes" : "目录操作", children: <CatalogChanges en={en} catalogName={catalogName} onGenerate={insertGenerated} /> },
            ...(manager ? [{ key: "grants", label: en ? "Table grants" : "表授权", children: <>
              <Space wrap className="sql-grant-form">
                <Select showSearch optionFilterProp="label" aria-label={en ? "Grant user" : "授权用户"} placeholder={en ? "Select a user" : "选择用户"}
                  value={grantUser} onChange={setGrantUser} options={grants.users.map(({ id, name, tenant }) => ({ value: id, label: `${name} (${tenant})` }))} />
                <Select value={grantScope} onChange={(value) => {
                  setGrantScope(value);
                  setGrantTable(value === "catalog" ? catalogName : "");
                  setPinUUID(false);
                  setGrantActions(selectPreset(grantPreset, value));
                }} options={[{ value: "table", label: tableLabel }, { value: "view", label: en ? "View" : "视图" },
                  { value: "namespace", label: en ? "Namespace" : "命名空间" },
                  ...(grants.catalogAdmin ? [{ value: "catalog", label: en ? "Catalog" : "目录" }] : [])]} />
                <AutoComplete aria-label={en ? "Catalog resource" : "目录资源"}
                  placeholder={en ? "Enter or select a qualified resource name" : "输入或选择资源全名"}
                  disabled={grantScope === "catalog"} value={grantTable} onChange={setGrantTable}
                  filterOption={(input, option) => !!option?.value.toLowerCase().includes(input.toLowerCase())}
                  options={catalogItems.filter((item) => item.kind === grantScope).map(({ name: value }) => ({ value }))} />
                <Select value={grantPreset} onChange={(value) => { setGrantPreset(value); setGrantActions(selectPreset(value, grantScope)); }}
                  options={(Object.keys(grantPresets) as Preset[]).map((value) => ({ value, label: presetLabels[value][en ? 0 : 1] }))} />
                <Button type="primary" disabled={!grantUser || !grantTable.trim() || !grantActions.length} onClick={() => {
                  if (grantUser) void updateGrant("PUT", grantUser, grantScope, grantTable.trim(), grantActions);
                }}>{en ? "Save grant" : "保存授权"}</Button>
              </Space>
              <Collapse size="small" items={[{ key: "privileges", label: en ? "Advanced privileges" : "高级权限", children: <Space wrap>
                <Select mode="multiple" className="sql-advanced-privileges" value={grantActions} onChange={setGrantActions}
                  aria-label={en ? "Privileges" : "权限"} options={levels.filter((action) => availablePrivilege(grantScope, action))
                    .map((value) => ({ value, label: privilegeLabels[value][en ? 0 : 1] }))} />
                {(grantScope === "table" || grantScope === "view") && <Checkbox checked={pinUUID} onChange={(event) => setPinUUID(event.target.checked)}>
                  {en ? "Pin to the current object UUID" : "绑定当前对象 UUID"}
                </Checkbox>}
              </Space> }]} />
              <Table rowKey={(item) => item.userId + ":" + item.scope + ":" + item.table} size="small" dataSource={grants.grants} scroll={{ x: "max-content" }}
                pagination={{ pageSize: 10 }} columns={[
                  { title: en ? "User" : "用户", render: (_, item) => grants.users.find((user) => user.id === item.userId)?.name ?? item.userId },
                  { title: en ? "Tenant" : "租户", render: (_, item) => grants.users.find((user) => user.id === item.userId)?.tenant ?? "—" },
                  { title: en ? "Resource" : "资源", dataIndex: "table" },
                  { title: en ? "Privileges" : "权限", render: (_, item) => item.actions.map((action) => privilegeLabels[action as keyof typeof privilegeLabels]?.[en ? 0 : 1] ?? action).join(", ") },
                  { title: en ? "Actions" : "操作", render: (_, item) => (item.scope !== "catalog" || grants.catalogAdmin) && <Space>
                    <Button type="link" onClick={() => { setGrantUser(item.userId); setGrantTable(item.table); setGrantScope(item.scope); setGrantActions(item.actions); setPinUUID(!!item.tableUuid); }}>{en ? "Edit" : "编辑"}</Button>
                    <Popconfirm title={en ? "Revoke this grant?" : "撤销该资源授权？"} onConfirm={() => updateGrant("DELETE", item.userId, item.scope, item.table, [])}>
                      <Button danger type="link">{en ? "Revoke" : "撤销"}</Button>
                    </Popconfirm>
                  </Space> },
                ]} />
            </> }] : []),
          ]} />
        </Card>
      </div>
    </div>
  </div>;
}

function CatalogChanges({ en, catalogName, onGenerate }: { en: boolean; catalogName: string; onGenerate: (statement: string) => void }) {
  const [scope, setScope] = useState<"namespace" | "table">("namespace");
  const [operation, setOperation] = useState("create");
  const [name, setName] = useState("");
  const [comment, setComment] = useState("");
  const [fields, setFields] = useState("id BIGINT");
  const parts = name.trim().split(".");
  const valid = parts[0] === catalogName && parts.length >= (scope === "table" ? 3 : 2) && parts.length <= (scope === "table" ? 8 : 7) &&
    parts.slice(1).every((part) => /^[A-Za-z_][A-Za-z0-9_-]{0,127}$/.test(part));
  function generate() {
    if (!valid) return;
    const relation = quoteRelation(name.trim());
    const entity = scope === "table" ? "TABLE" : "NAMESPACE";
    const literal = "'" + comment.replaceAll("\\", "\\\\").replaceAll("'", "\\'") + "'";
    switch (operation) {
      case "delete": onGenerate(`DROP ${entity} ${relation};`); break;
      case "comment": onGenerate(`COMMENT ON ${entity} ${relation} IS ${comment ? literal : "NULL"};`); break;
      default: {
        const schema = scope === "table" ? ` (\n${fields.trim()}\n) USING iceberg` : "";
        onGenerate(`CREATE ${entity} ${relation}${schema}${comment ? ` COMMENT ${literal}` : ""};`);
      }
    }
  }
  return <Space direction="vertical" className="sql-full-width">
    <Space wrap>
      <Select value={scope} onChange={setScope} options={[
        { value: "namespace", label: en ? "Namespace" : "命名空间" },
        { value: "table", label: en ? "Table" : "表" },
      ]} />
      <Select value={operation} onChange={setOperation} options={[
        { value: "create", label: en ? "Create" : "创建" },
        { value: "comment", label: en ? "Edit comment" : "编辑备注" },
        { value: "delete", label: en ? "Remove from catalog" : "从目录移除" },
      ]} />
    </Space>
    <Input aria-label={en ? "Qualified resource" : "资源全名"} placeholder={catalogName + (scope === "namespace" ? ".namespace" : ".namespace.table")} value={name} onChange={(event) => setName(event.target.value)} />
    {operation !== "delete" && <Input aria-label={en ? "Comment" : "备注"} placeholder={en ? "Comment" : "备注"} value={comment} onChange={(event) => setComment(event.target.value)} maxLength={1024} />}
    {operation === "create" && scope === "table" && <Input.TextArea aria-label={en ? "Columns (Spark SQL)" : "列定义（Spark SQL）"} value={fields} rows={4} onChange={(event) => setFields(event.target.value)} />}
    <Button type="primary" disabled={!valid || (operation === "create" && scope === "table" && !fields.trim())}
      onClick={generate}>{en ? "Insert SQL into editor" : "插入 SQL 到编辑器"}</Button>
  </Space>;
}
