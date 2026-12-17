import {useUnsaved} from '../unsaved';
import {StorageAudit} from '../components/StorageAudit';
import {
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  FileTextOutlined,
  FileOutlined,
  FolderOutlined,
  LinkOutlined,
  ReloadOutlined,
  FileAddOutlined,
  FolderAddOutlined,
  UploadOutlined,
} from "@ant-design/icons";
import {
  Alert,
  App,
  Dropdown,
  Breadcrumb,
  Button,
  Card,
  Checkbox,
  Drawer,
  Empty,
  Form,
  Input,
  Pagination,
  Modal,
  Popconfirm,
  Progress,
  Select,
  Space,
  Spin,
  Table,
  Tabs,
  Tag,
  Typography,
} from "antd";
import type { TableProps } from "antd";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { FilePreview } from "../components/FilePreview";
import { MoreOutlined } from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
import { hasPermission } from "../permissions";
import { runtimeConfig } from "../runtimeConfig";
import { useAuth } from "../auth";
import { useI18n } from "../i18n";
import { PageHeader } from "../components/PageHeader";
import { formatTimestamp } from "../utils";
import {
  storageActions,
  storageAllowed,
  storageService,
  TEXT_LIMIT,
  formatStorageSize,
  isStorageText,
  textExtensions,
  type PolicyInfo,
  type StorageAction,
  type StorageConnection,
  type StorageInfo,
  type StorageObject,

  type StorageSort,
  type StorageTarget,
} from "../objectStorage";
const StorageTextEditor = lazy(() => import("../components/StorageTextEditor"));
import {
  draftFolderPath,
  draftFolderRows,
  materializeDraftFolders,
} from "../storageFolders";

const errors: Record<string, [string, string]> = {
  preview_busy: [
    "正在预览其他文件，请稍后重试",
    "Another preview is in progress. Retry shortly.",
  ],
  preview_size_limit: [
    "仅可预览非空且不超过 16 MiB 的数据文件",
    "Preview requires a nonempty file of at most 16 MiB",
  ],
  preview_memory_limit: [
    "文件解码超出内存预算。请下载查看，或联系管理员检查 previewDecodeMemoryMiB。",
    "Decoder memory limit reached. Download the file or ask an administrator to check previewDecodeMemoryMiB.",
  ],
  preview_cpu_limit: [
    "解码已达到 CPU 时间上限，请缩小搜索范围或下载文件。",
    "Decoder CPU time limit reached. Narrow the search or download the file.",
  ],
  preview_timeout: [
    "读取或解码超时，请稍后重试。",
    "Reading or decoding timed out. Try again later.",
  ],
  preview_incomplete: [
    "文件读取不完整，请刷新后重试。",
    "File read was incomplete. Refresh and retry.",
  ],
  preview_read_failed: [
    "读取对象时连接中断或存储服务返回错误，请稍后重试。",
    "Storage returned an error while reading the object. Try again later.",
  ],
  preview_decoder_unavailable: [
    "预览解码器无法启动，请联系管理员检查对象存储插件日志。",
    "The preview decoder could not start. Ask an administrator to check the object storage plugin logs.",
  ],
  preview_unsupported: [
    "暂不支持文件中的编码或列类型。",
    "This encoding or column type is not supported.",
  ],
  preview_invalid_file: [
    "无法解析文件结构或数据，请检查格式和文件完整性。",
    "Invalid file structure or data. Check the format and file integrity.",
  ],
  preview_decode_failed: [
    "解码器运行失败，请查看对象存储插件日志。",
    "Decoder failed. Check the object storage plugin logs.",
  ],
  text_too_large: [
    "文件超过编辑大小上限，不能保存",
    "File exceeds the editable size limit; cannot save",
  ],
  not_text: [
    "不支持此文件类型或编码，请下载查看",
    "Unsupported file type or encoding; download instead",
  ],
  version_conflict: [
    "对象已经变化或目标已存在，请刷新后重试",
    "Object changed or destination exists; refresh before retrying",
  ],
  access_denied: [
    "没有访问此目录或执行此操作的权限",
    "No permission for this directory or action",
  ],
  invalid_folder_name: [
    "请输入有效相对目录名，不能包含空路径、..、反斜杠或控制字符。",
    "Enter a valid relative folder name without empty segments, .., backslashes or control characters.",
  ],
  storage_unavailable: [
    "对象存储服务不可用，请检查插件并重试",
    "Object storage unavailable; check the plugin and retry",
  ],
  upload_busy: ["上传正在处理中，请稍后重试", "Upload is busy; retry shortly"],
  upload_not_pending: [
    "上传已结束，请刷新确认对象状态",
    "Upload has ended; refresh to check the object",
  ],
  invalid_ticket: [
    "上传凭证已失效，请重新上传",
    "Upload ticket expired or invalid; restart the upload",
  ],
  conditional_writes_not_supported: [
    "此连接未启用安全条件写，不能上传或编辑",
    "Safe conditional writes are disabled for this connection",
  ],
  mock_upload_limit: [
    "Mock 仅支持不超过 1 MiB 的文本上传；大文件请用本机插件测试",
    "Mock accepts text uploads up to 1 MiB; use the local plugin for larger files",
  ],
  operation_audit_pending: [
    "操作可能已生效，审计结果待确认，请刷新检查，不要重复覆盖",
    "Operation may have applied; audit pending. Refresh instead of overwriting again",
  ],
};
export default function ObjectStoragePage() {
  const { session } = useAuth();
  const { locale } = useI18n();
  const en = locale === "en-US";
  const {message,modal}=App.useApp();
  const service = storageService(session);
  const route = useNavigate();
  const [sample, setSample] = useState<StorageTarget>();
  const isData = (name: string) => /\.(parquet|orc|avro)$/i.test(name);
  const openData = (o: StorageObject) => {
    if (o.size > 16777216 || !o.size) {
      message.warning(errors.preview_size_limit[en ? 1 : 0]);
      return;
    }
    setSample(target(o.key));
  };
  const linkedActions = (o: StorageObject) => {
    if (!allowed("read", o.key)) return null;
    const actions = [];
    const readDraft = async (sql: boolean) => {
      try {
        const draft = await service.text(target(o.key));
        if (draft.truncated || (sql && o.size > 32768)) {
          message.warning(
            text("内容过大，无法导入", "File exceeds the import limit"),
          );
          return;
        }
        if (sql)
          route("/sql", {
            state: { file: o.key.split("/").pop(), sql: draft.content },
          });
        else route("/submit", { state: { manifest: draft.content } });
      } catch (e) {
        message.error(report(e));
      }
    };
    if (
      /\.sql$/i.test(o.key) &&
      runtimeConfig.features.sql &&
      hasPermission(session, "sqlQuery")
    )
      actions.push({
        key: "sql",
        label: text("在 SQL 工作台打开", "Open in SQL workspace"),
        onClick: () => void readDraft(true),
      });
    if (runtimeConfig.features.submit && hasPermission(session, "submit")) {
      if (/\.ya?ml$/i.test(o.key))
        actions.push({
          key: "yaml",
          label: text("导入作业 YAML", "Import job YAML"),
          onClick: () => void readDraft(false),
        });
      if (/\.(py|jar)$/i.test(o.key))
        actions.push({
          key: "app",
          label: text("生成 Spark 作业草稿", "Create Spark job draft"),
          onClick: () =>
            route("/submit", {
              state: {
                mainFile:
                  (connection?.provider === "gcs" ? "gs://" : "s3a://") +
                  root?.bucket +
                  "/" +
                  o.key,
              },
            }),
        });
    }
    if (isData(o.key))
      actions.push({
        key: "preview",
        label: text("预览数据", "Preview data"),
        onClick: () => void openData(o),
      });
    return actions.length ? (
      <Dropdown trigger={["click"]} menu={{ items: actions }}>
        <Button
          icon={<MoreOutlined />}
          aria-label={text("开发操作", "Development actions")}
        />
      </Dropdown>
    ) : null;
  };
  const text = (zh: string, english: string) => (en ? english : zh);
  const [info, setInfo] = useState<StorageInfo>();
  const [selected, setSelected] = useState("");
  const selectedRef = useRef(selected);
  selectedRef.current = selected;
  const previewRevision = useRef(0);
  const [prefix, setPrefix] = useState("");
  const [objects, setObjects] = useState<StorageObject[]>([]);
  const [total, setTotal] = useState<number>();
  const [hasNext, setHasNext] = useState(false);
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const [sort, setSort] = useState<{
    field: StorageSort;
    order: "ascend" | "descend";
  }>();
  const cursorListing = useRef<{ query: string; cursors: string[] }>();
  const listRequest = useRef<AbortController>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [tab, setTab] = useState("files");
  const [draftFolders, setDraftFolders] = useState<string[]>([]);
  const [folderOpen, setFolderOpen] = useState(false);
  const [folderName, setFolderName] = useState("");
  const [folderError, setFolderError] = useState("");
  const [preview, setPreview] = useState<{
    object: StorageObject;
    content: string;
    truncated?: boolean;
    readOnly?: boolean;
    creating?: boolean;
  }>();
  const original=useRef('');
 const dirty=!!preview&&preview.content!==original.current;
 useUnsaved(dirty)
 const [saving, setSaving] = useState(false);
  const [copy, setCopy] = useState<StorageObject>();
  const [copyKey, setCopyKey] = useState("");
  const [progress, setProgress] = useState<number>();
  const [file, setFile] = useState<File>();
  const [uploadOpen, setUploadOpen] = useState(false);
  const [resume, setResume] = useState(false);
  const uploadController = useRef<AbortController>();
  const requestRevision = useRef(0);
  const listRevision = useRef(0);
  const [policies, setPolicies] = useState<PolicyInfo>({
    grants: [],
    users: [],
  });
  const [grantOpen, setGrantOpen] = useState(false);
  const [grantForm] = Form.useForm();

  const root = selected
    ? (JSON.parse(selected) as {
        connection: string;
        bucket: string;
        prefix: string;
      })
    : undefined;
  const connection = info?.connections.find((c) => c.id === root?.connection);
  const textLimit = info?.textMaxBytes ?? TEXT_LIMIT;
  const target = (key = prefix): StorageTarget => ({
    connection: root?.connection || "",
    bucket: root?.bucket || "",
    key,
  });
  const allowed = (a: StorageAction, key = prefix) =>
    storageAllowed(session, connection, root?.bucket || "", key, a);
  const report = (e: unknown) => {
    const code = e instanceof Error ? e.message : "storage_unavailable";
    const value = errors[code];
    return value
      ? value[en ? 1 : 0]
      : text("请求失败：", "Request failed: ") + code;
  };
  const load = useCallback(async () => {
    const rev = ++requestRevision.current;
    setBusy(true);
    setError("");
    try {
      const x = await service.info();
      if (rev !== requestRevision.current) return;
      setInfo(x);
      setSelected((old) => {
        if (old) {
          const r = JSON.parse(old) as {
            connection: string;
            bucket: string;
            prefix: string;
          };
          if (
            x.connections.some(
              (c) =>
                c.id === r.connection &&
                c.roots.some(
                  (g) => g.bucket === r.bucket && g.prefix === r.prefix,
                ),
            )
          )
            return old;
        }
        const c = x.connections.find((c) =>
          c.roots.some((g) => g.actions.includes("list")),
        );
        const g = c?.roots.find((g) => g.actions.includes("list"));
        return c && g
          ? JSON.stringify({
              connection: c.id,
              bucket: g.bucket,
              prefix: g.prefix,
            })
          : "";
      });
    } catch (e) {
      if (rev === requestRevision.current)
        setError(e instanceof Error ? e.message : "storage_unavailable");
    } finally {
      if (rev === requestRevision.current) setBusy(false);
    }
  }, [service]);
  useEffect(() => {
    void load();
    return () => {
      requestRevision.current++;
      listRevision.current++;
    };
  }, [load, session?.id, session?.role]);
  useEffect(() => {
    setDraftFolders([]);
    setFolderOpen(false);
    setSample(undefined);
  }, [selected, session?.id, session?.tenantId]);
  useEffect(() => {
    setSearchInput("");
    setSearch("");
    if (selected) {
      const r = JSON.parse(selected) as { prefix: string };
      setPrefix(r.prefix);
    } else {
      setPrefix("");
      setObjects([]);
    }
    setPage(1);
    setTotal(undefined);
    setPreview(undefined);
    setCopy(undefined);
    previewRevision.current++;
  }, [selected]);
  const refreshList = useCallback(
    async (refresh = false) => {
      if (!selected || selectedRef.current !== selected) return;
      const r = JSON.parse(selected) as {
        connection: string;
        bucket: string;
        prefix: string;
      };
      if (!prefix.startsWith(r.prefix)) return;
      listRequest.current?.abort();
      const controller = new AbortController();
      listRequest.current = controller;
      const rev = ++listRevision.current;
      const current = () =>
        rev === listRevision.current && !controller.signal.aborted;
      const listTarget = {
        connection: r.connection,
        bucket: r.bucket,
        key: prefix,
      };
      const query = JSON.stringify([selected, prefix, search, pageSize]);
      const fallback =
        !refresh && cursorListing.current?.query === query
          ? cursorListing.current
          : undefined;
      setBusy(true);
      setError("");
      try {
        if (!fallback) {
          try {
            const result = await service.listPage(
              listTarget,
              {
                page,
                limit: pageSize,
                search,
                sort: sort?.field,
                direction: sort
                  ? sort.order === "ascend"
                    ? "asc"
                    : "desc"
                  : undefined,
                refresh,
              },
              controller.signal,
            );
            if (!current()) return;
            if (typeof result.total === "number") {
              cursorListing.current = undefined;
              setTotal(result.total);
              setHasNext(false);
              setObjects(result.objects);
              if (result.page !== page) setPage(result.page);
              if (result.objects.length)
                setDraftFolders((items) =>
                  materializeDraftFolders(items, prefix),
                );
              return;
            }
          } catch (e) {
            if (!(e instanceof Error) || e.message !== "directory_too_large")
              throw e;
          }
        }
        // Keep delimiter-based browsing available when an exact listing exceeds
        // the directory scan budget. In that case only visited pages have cursors.
        const cursors = fallback?.cursors ?? [""];
        const cursorPage = Math.min(page, cursors.length);
        let out = await service.list(
          listTarget,
          cursors[cursorPage - 1],
          search,
          pageSize,
          controller.signal,
        );
        const seen = new Set<string>();
        while (search && !out.objects.length && out.next) {
          if (!current()) return;
          if (seen.has(out.next)) throw new Error("invalid_cursor");
          seen.add(out.next);
          out = await service.list(
            listTarget,
            out.next,
            search,
            pageSize,
            controller.signal,
          );
        }
        if (current()) {
          const next = cursors.slice(0, cursorPage);
          if (out.next) next.push(out.next);
          cursorListing.current = { query, cursors: next };
          setTotal(undefined);
          setHasNext(Boolean(out.next));
          if (cursorPage !== page) setPage(cursorPage);
          setObjects(out.objects);
          if (out.objects.length)
            setDraftFolders((items) => materializeDraftFolders(items, prefix));
        }
      } catch (e) {
        if (current()) {
          setObjects([]);
          setTotal(undefined);
          setHasNext(false);
          setError(e instanceof Error ? e.message : "storage_unavailable");
        }
      } finally {
        if (current()) setBusy(false);
      }
    },
    [service, selected, prefix, page, pageSize, search, sort],
  );
  useEffect(() => {
    void refreshList();
    return () => {
      listRevision.current++;
      listRequest.current?.abort();
    };
  }, [refreshList]);
  const navigate = (value: string) => {
    if (value === prefix && !search && page === 1) return;
    listRevision.current++;
    setSearch("");
    setSearchInput("");
    setObjects([]);
    setTotal(undefined);
    setHasNext(false);
    setPrefix(value);
    setPage(1);
    setPreview(undefined);
    previewRevision.current++;
  };
  const showText = async (o: StorageObject) => {
    const revision = ++previewRevision.current;
    const origin = selected;
    try {
      const out = await service.text(target(o.key));
      if (
        origin === selectedRef.current &&
        revision === previewRevision.current
      )
        {original.current=out.content;setPreview(out);}
    } catch (e) {
      void message.error(report(e));
    }
  };
  const mutate = async (fn: () => Promise<unknown>) => {
    setSaving(true);
    try {
      await fn();
      void message.success(text("操作成功", "Operation completed"));
      await refreshList(true);
    } catch (e) {
      void message.error(report(e));
    } finally {
      setSaving(false);
    }
  };
  const upload = async () => {
    if (!file || !root) return;
    if (file.size > (info?.maxUploadBytes || 0)) {
      void message.error(
        text("超过上传大小上限", "Upload size limit exceeded"),
      );
      return;
    }
    const controller = new AbortController();
    uploadController.current = controller;
    setProgress(0);
    try {
      await service.upload(
        target(prefix + file.name),
        file,
        setProgress,
        controller.signal,
        resume,
      );
      setDraftFolders((items) =>
        materializeDraftFolders(items, prefix + file.name),
      );
      setUploadOpen(false);
      setFile(undefined);
      void message.success(text("上传完成", "Upload completed"));
      await refreshList(true);
    } catch (e) {
      void message.error(
        controller.signal.aborted
          ? text("已请求取消上传", "Upload cancellation requested")
          : report(e),
      );
    } finally {
      setProgress(undefined);
      uploadController.current = undefined;
    }
  };
  const loadPolicies = async () => {
    try {
      setPolicies(await service.policies());
    } catch (e) {
      void message.error(report(e));
    }
  };
  useEffect(() => {
    if (tab === "permissions") void loadPolicies();

  }, [tab, session?.id]);
  const roots =
    info?.connections.flatMap((c) =>
      c.roots
        .filter((g) => g.actions.includes("list"))
        .map((g) => ({
          value: JSON.stringify({
            connection: c.id,
            bucket: g.bucket,
            prefix: g.prefix,
          }),
          label: `${c.name} · ${g.bucket}/${g.prefix}`,
        })),
    ) || [];
  const crumbs = [
    { title: root?.bucket || "", onClick: () => root && navigate(root.prefix) },
    ...(root
      ? prefix
          .slice(root.prefix.length)
          .split("/")
          .filter(Boolean)
          .map((segment, index, segments) => ({
            title: segment,
            onClick: () =>
              navigate(
                root.prefix + segments.slice(0, index + 1).join("/") + "/",
              ),
          }))
      : []),
  ];
  const connections = info?.connections || [];
  const pendingRows = draftFolderRows(
    draftFolders,
    prefix,
    objects,
    (key) => allowed("list", key) && allowed("upload", key),
  );
  const visibleObjects = [
    ...(search || page !== 1 ? [] : pendingRows),
    ...objects,
  ];
  const copyPath = async (key: string) => {
    try {
      await navigator.clipboard.writeText(`${root?.bucket}/${key}`);
      void message.success(text("路径已复制", "Path copied"));
    } catch {
      void message.error(text("复制失败", "Copy failed"));
    }
  };
  const sortObjects: TableProps<StorageObject>["onChange"] = (
    _,
    __,
    sorter,
  ) => {
    const value = Array.isArray(sorter) ? sorter[0] : sorter;
    setSort(
      value?.order
        ? { field: value.columnKey as StorageSort, order: value.order }
        : undefined,
    );
    setPage(1);
  };
  const canSort = total !== undefined || !cursorListing.current;
  const currentDraft = draftFolders.includes(prefix);
  return (
    <div className="object-storage-page">
      <Drawer
        width="85%"
        title={sample?.key}
        open={!!sample}
        onClose={() => setSample(undefined)}
      >
        {sample && (
          <FilePreview
            key={JSON.stringify(sample)}
            en={en}
            target={sample}
            load={service.preview}
            report={report}
          />
        )}
      </Drawer>
      <PageHeader
        title={text("对象存储", "Object storage")}
        subtitle={text(
          "按目录授权的文件访问 · 独立无状态插件",
          "Prefix-authorized file access · independent stateless plugin",
        )}
        extra={
          <Button
            icon={<ReloadOutlined />}
            onClick={async () => {
              await load();
              if (tab === "permissions") await loadPolicies();
            }}
          >
            {text("刷新连接", "Refresh connections")}
          </Button>
        }
      />
      {error && (
        <Alert
          type="error"
          showIcon
          message={report(new Error(error))}
          action={
            <Button onClick={() => void load().then(() => refreshList(true))}>
              {text("重试", "Retry")}
            </Button>
          }
          style={{ marginBottom: 16 }}
        />
      )}
      <Card>
        <Tabs
          activeKey={tab}
          onChange={setTab}
          items={[
            {
              key: "files",
              label: text("文件浏览", "Files"),
              children: (
                <>
                  <Space wrap style={{ marginBottom: 16, width: "100%" }}>
                    <Select
                      aria-label={text("存储目录", "Storage root")}
                      value={selected || undefined}
                      placeholder={text(
                        "选择已授权目录",
                        "Select an authorized root",
                      )}
                      options={roots}
                      disabled={saving || uploadOpen}
                      onChange={setSelected}
                      style={{ width: 440, maxWidth: "75vw" }}
                    />
                    <Tag color="blue">
                      {connection?.provider.toUpperCase() || "S3 / GCS"}
                    </Tag>
                    <Button
                      icon={<ReloadOutlined />}
                      disabled={!root}
                      onClick={() => void refreshList(true)}
                    />
                    <Button
                      icon={<CopyOutlined />}
                      disabled={!root}
                      onClick={() => {
                        void navigator.clipboard
                          .writeText(`${root?.bucket}/${prefix}`)
                          .then(() =>
                            message.success(text("路径已复制", "Path copied")),
                          )
                          .catch(() =>
                            message.error(text("复制失败", "Copy failed")),
                          );
                      }}
                    >
                      {text("复制目录路径", "Copy folder path")}
                    </Button>
                    <Button
                      type="primary"
                      icon={<UploadOutlined />}
                      aria-label={text("上传文件", "Upload file")}
                      disabled={!allowed("upload") || !connection?.editable}
                      onClick={() => {
                        setUploadOpen(true);
                        setResume(false);
                      }}
                    >
                      {text("上传文件", "Upload file")}
                    </Button>
                    <Button
                      icon={<FileAddOutlined />}
                      aria-label={text("新建文本文件", "New text file")}
                      disabled={
                        !allowed("upload") || !connection?.editable || saving
                      }
                      onClick={() => {
                        previewRevision.current++;
                        original.current = "";
                        setPreview({
                          creating: true,
                          content: "",
                          object: {
                            key: prefix + "untitled.txt",
                            size: 0,
                            modified: "",
                            directory: false,
                            version: "",
                          },
                        });
                      }}
                    >
                      {text("新建文本文件", "New text file")}
                    </Button>
                    <Button
                      icon={<FolderAddOutlined />}
                      aria-label={text("新建文件夹", "New folder")}
                      disabled={
                        !allowed("list") ||
                        !allowed("upload") ||
                        !connection?.editable ||
                        saving
                      }
                      onClick={() => {
                        setFolderName("");
                        setFolderError("");
                        setFolderOpen(true);
                      }}
                    >
                      {text("新建文件夹", "New folder")}
                    </Button>
                  </Space>
                  {root && (
                    <Breadcrumb
                      items={crumbs}
                      style={{ marginBottom: 16, overflowWrap: "anywhere" }}
                    />
                  )}
                  {currentDraft && (
                    <Alert
                      type="info"
                      showIcon
                      style={{ marginBottom: 16 }}
                      message={text(
                        "临时文件夹：上传文件或保存文本后才会在对象存储中形成真实目录；刷新页面后，未保存的临时目录会消失。",
                        "Draft folder: upload a file or save text here to persist the prefix in object storage. Unsaved folders disappear on page reload.",
                      )}
                    />
                  )}
                  <Input.Search
                    aria-label={text("搜索当前目录", "Search current prefix")}
                    placeholder={text("搜索", "Search")}
                    value={searchInput}
                    maxLength={256}
                    allowClear
                    enterButton={text("搜索", "Search")}
                    disabled={!root}
                    onChange={(e) => setSearchInput(e.target.value)}
                    onSearch={(value) => {
                      const term = value.trim();
                      if (term === search && page === 1) return;
                      setSearch(term);
                      setPage(1);
                    }}
                    style={{ maxWidth: 680, marginBottom: 16 }}
                  />
                  {!root && !busy ? (
                    <Empty
                      description={text(
                        "暂无可浏览目录，请联系管理员配置授权",
                        "No browsable directories; ask an administrator for access",
                      )}
                    />
                  ) : (
                    <Table
                      size="small"
                      rowKey="key"
                      loading={busy}
                      dataSource={visibleObjects}
                      pagination={false}
                      scroll={{ x: 900 }}
                      onChange={sortObjects}
                      columns={[
                        {
                          title: text("名称", "Name"),
                          dataIndex: "key",
                          key: "name",
                          sorter: canSort,
                          sortOrder:
                            sort?.field === "name" && canSort
                              ? sort.order
                              : null,
                          width: 390,
                          render: (_: string, o: StorageObject) => (
                            <Space>
                              <span>
                                {o.directory ? (
                                  <FolderOutlined
                                    style={{ color: "#d8a534" }}
                                  />
                                ) : isStorageText(o.key) ? (
                                  <FileTextOutlined />
                                ) : (
                                  <FileOutlined style={{ color: "#8492a6" }} />
                                )}
                              </span>
                              <Button
                                type="link"
                                style={{
                                  maxWidth: 330,
                                  whiteSpace: "normal",
                                  overflowWrap: "anywhere",
                                  textAlign: "left",
                                  height: "auto",
                                }}
                                disabled={
                                  !o.directory && !allowed("read", o.key)
                                }
                                onClick={() =>
                                  o.directory
                                    ? navigate(o.key)
                                    : isData(o.key)
                                      ? void openData(o)
                                      : void showText(o)
                                }
                              >
                                {o.key.slice(prefix.length) || o.key}
                              </Button>
                              {pendingRows.some(
                                (draft) => draft.key === o.key,
                              ) && <Tag>{text("临时", "Draft")}</Tag>}
                            </Space>
                          ),
                        },
                        {
                          title: text("大小", "Size"),
                          key: "size",
                          sorter: canSort,
                          sortOrder:
                            sort?.field === "size" && canSort
                              ? sort.order
                              : null,
                          width: 110,
                          render: (_: unknown, o: StorageObject) =>
                            o.directory ? "—" : formatStorageSize(o.size),
                        },
                        {
                          title: text("修改时间", "Modified"),
                          key: "modified",
                          sorter: canSort,
                          sortOrder:
                            sort?.field === "modified" && canSort
                              ? sort.order
                              : null,
                          width: 200,
                          render: (_: unknown, o: StorageObject) =>
                            o.directory ? "—" : formatTimestamp(o.modified),
                        },
                        {
                          title: text("操作", "Actions"),
                          width: 254,
                          render: (_: unknown, o: StorageObject) =>
                            o.directory ? (
                              <Space>
                                <Button
                                  aria-label={text(
                                    "复制目录路径",
                                    "Copy folder path",
                                  )}
                                  icon={<CopyOutlined />}
                                  onClick={() => void copyPath(o.key)}
                                />
                                {pendingRows.some(
                                  (draft) => draft.key === o.key,
                                ) && (
                                  <Button
                                    aria-label={text(
                                      "移除临时文件夹",
                                      "Remove draft folder",
                                    )}
                                    onClick={() =>
                                      setDraftFolders((items) =>
                                        items.filter(
                                          (key) => !key.startsWith(o.key),
                                        ),
                                      )
                                    }
                                  >
                                    {text("移除", "Remove")}
                                  </Button>
                                )}
                              </Space>
                            ) : (
                              <Space>
                                {linkedActions(o)}
                                <Button
                                  aria-label={text("下载", "Download")}
                                  icon={<DownloadOutlined />}
                                  disabled={
                                    !allowed("download", o.key) ||
                                    o.size > (info?.maxDownloadBytes || 0)
                                  }
                                  onClick={() => {
                                    try {
                                      service.download(target(o.key));
                                    } catch (e) {
                                      void message.error(report(e));
                                    }
                                  }}
                                />
                                <Button
                                  aria-label={text("复制", "Copy")}
                                  icon={<CopyOutlined />}
                                  disabled={
                                    !allowed("copy-source", o.key) ||
                                    !connection?.editable
                                  }
                                  onClick={() => {
                                    setCopy(o);
                                    setCopyKey(
                                      (o.readOnly
                                        ? o.key.split("/").at(-1)
                                        : o.key) + ".copy",
                                    );
                                  }}
                                />
                                <Popconfirm
                                  title={text(
                                    "删除这个对象？此操作不可撤销",
                                    "Delete this object? This cannot be undone",
                                  )}
                                  onConfirm={() =>
                                    mutate(() =>
                                      service.delete(target(o.key), o.version),
                                    )
                                  }
                                >
                                  <Button
                                    aria-label={text("删除", "Delete")}
                                    danger
                                    icon={<DeleteOutlined />}
                                    disabled={
                                      o.readOnly || !allowed("delete", o.key)
                                    }
                                  />
                                </Popconfirm>
                                <Button
                                  aria-label={text(
                                    "复制文件路径",
                                    "Copy file path",
                                  )}
                                  title={text("复制文件路径", "Copy file path")}
                                  icon={<LinkOutlined />}
                                  onClick={() => void copyPath(o.key)}
                                />
                              </Space>
                            ),
                        },
                      ]}
                    />
                  )}
                  {root && total !== undefined && (
                    <Pagination
                      align="center"
                      style={{ marginTop: 16, flexWrap: "wrap" }}
                      current={page}
                      total={total}
                      pageSize={pageSize}
                      pageSizeOptions={[10, 20, 50, 100]}
                      showSizeChanger
                      showQuickJumper
                      showTotal={(count) =>
                        text(`总条目为：${count}`, `Total items: ${count}`)
                      }
                      disabled={busy}
                      onChange={(nextPage, nextSize) => {
                        setPage(nextSize === pageSize ? nextPage : 1);
                        setPageSize(nextSize);
                      }}
                    />
                  )}
                  {root &&
                    total === undefined &&
                    cursorListing.current &&
                    !error && (
                      <Space
                        wrap
                        style={{
                          display: "flex",
                          justifyContent: "center",
                          marginTop: 16,
                        }}
                      >
                        <Typography.Text type="secondary">
                          {text(
                            "目录较大，按顺序浏览",
                            "Sequential browsing for this large directory",
                          )}
                        </Typography.Text>
                        <Button
                          disabled={page === 1 || busy}
                          onClick={() => setPage(page - 1)}
                        >
                          {text("上一页", "Previous")}
                        </Button>
                        <Typography.Text strong>{page}</Typography.Text>
                        <Button
                          disabled={!hasNext || busy}
                          onClick={() => setPage(page + 1)}
                        >
                          {text("下一页", "Next")}
                        </Button>
                        <Select
                          aria-label={text("每页条数", "Items per page")}
                          value={pageSize}
                          options={[10, 20, 50, 100].map((value) => ({
                            value,
                            label: text(`${value} / 页`, `${value} / page`),
                          }))}
                          disabled={busy}
                          onChange={(value) => {
                            setPageSize(value);
                            setPage(1);
                          }}
                        />
                      </Space>
                    )}
                </>
              ),
            },
            ...(session?.role === "admin"
              ? [
                  {
                    key: "permissions",
                    label: text("目录权限", "Prefix permissions"),
                    children: (
                      <>
                        <Alert
                          type="info"
                          showIcon
                          message={text(
                            "管理员可跨租户配置用户的存储桶、目录前缀与操作权限，但授权范围不得超出管理员自身权限。授权归属于目标用户的实际租户；用户访问同时受该租户的对象存储权限约束。Helm 初始授权仅在首次匹配用户时应用。",
                            "Administrators may manage bucket, prefix and operation permissions across tenants, within their own access scope. Grants belong to the target user’s actual tenant, and access also requires that tenant’s object storage permission. Helm bootstrap grants are applied once when the matching account becomes available.",
                          )}
                          style={{ marginBottom: 16 }}
                        />
                        <Button
                          type="primary"
                          onClick={() => {
                            void loadPolicies();
                            grantForm.resetFields();
                            grantForm.setFieldsValue({
                              connection: connection?.id,
                              bucket: root?.bucket,
                              prefix: root?.prefix,
                              actions: ["list", "read", "download"],
                            });
                            setGrantOpen(true);
                          }}
                        >
                          {text("添加或更新授权", "Add or update grant")}
                        </Button>
                        <Table
                          style={{ marginTop: 16 }}
                          rowKey="id"
                          size="small"
                          dataSource={policies.grants}
                          scroll={{ x: 1080 }}
                          columns={[
                            {
                              title: text("用户", "User"),
                              render: (_: unknown, g) =>
                                policies.users.find((u) => u.id === g.userId)
                                  ?.username || g.userId,
                              width: 160,
                            },
                            {
                              title: text("租户", "Tenant"),
                              render: (_: unknown, g) => {
                                const u = policies.users.find(
                                  (u) =>
                                    u.id === g.userId &&
                                    u.tenantId === g.tenantId,
                                );
                                return u?.tenantName || g.tenantId;
                              },
                              width: 130,
                            },
                            {
                              title: text(
                                "连接 / Bucket",
                                "Connection / bucket",
                              ),
                              render: (_: unknown, g) =>
                                `${g.connection} / ${g.bucket}`,
                              width: 180,
                            },
                            {
                              title: "Prefix",
                              dataIndex: "prefix",
                              render: (v: string) =>
                                v || text("整个 Bucket", "Entire bucket"),
                              width: 230,
                            },
                            {
                              title: text("权限", "Permissions"),
                              dataIndex: "actions",
                              render: (v: string[]) =>
                                v.map((a) => <Tag key={a}>{a}</Tag>),
                            },
                            {
                              title: text("操作", "Actions"),
                              width: 90,
                              render: (_: unknown, g) => (
                                <Popconfirm
                                  title={text(
                                    "撤销该授权？",
                                    "Revoke this grant?",
                                  )}
                                  onConfirm={async () => {
                                    await mutate(() =>
                                      service.deleteGrant(g.id),
                                    );
                                    await loadPolicies();
                                    await load();
                                  }}
                                >
                                  <Button danger icon={<DeleteOutlined />} />
                                </Popconfirm>
                              ),
                            },
                          ]}
                        />
                      </>
                    ),
                  },
                  {
                    key: "audit",
                    label: text("存储操作记录", "Storage operations"),
                    children: <>{tab === "audit" && <StorageAudit />}</>,
                  },
                ]
              : []),
          ]}
        />
      </Card>
      <Drawer
        title={`${preview?.creating ? text("新建文本文件", "New text file") : text("文本预览", "Text preview")} · ${preview?.object.key || ""}`}
        width="min(1100px, 95vw)"
        destroyOnClose
        open={!!preview}
        closable={!saving}
        maskClosable={!saving}
        keyboard={!saving}
        onClose={() => {
          if (saving) return;
          const close = () => {
            previewRevision.current++;
            setPreview(undefined);
          };
          if (dirty)
            modal.confirm({
              title: text("放弃未保存的修改？", "Discard unsaved changes?"),
              onOk: close,
            });
          else close();
        }}
        extra={
          <Button
            type="primary"
            loading={saving}
            disabled={
              !preview ||
              preview.readOnly ||
              preview.truncated ||
              !allowed(
                preview.creating ? "upload" : "edit",
                preview.object.key,
              ) ||
              !isStorageText(preview.object.key) ||
              !connection?.editable ||
              new TextEncoder().encode(preview?.content || "").length >
                textLimit
            }
            onClick={() =>
              preview &&
              void mutate(async () => {
                const revision = previewRevision.current;
                const out = preview.creating
                  ? await service.create(
                      target(preview.object.key),
                      preview.content,
                    )
                  : await service.save(
                      target(preview.object.key),
                      preview.content,
                      preview.object.version,
                    );
                setDraftFolders((items) =>
                  materializeDraftFolders(items, preview.object.key),
                );
                if (revision === previewRevision.current) {
                  original.current = preview.content;
                  setPreview((current) =>
                    current && current.object.key === preview.object.key
                      ? { ...current, object: out, creating: false }
                      : current,
                  );
                }
              })
            }
          >
            {text("保存", "Save")}
          </Button>
        }
      >
        {preview?.creating && (
          <div style={{ marginBottom: 16 }}>
            <Input
              aria-label={text("文件路径", "File path")}
              value={preview.object.key}
              disabled={saving}
              onChange={(e) =>
                setPreview({
                  ...preview,
                  object: { ...preview.object, key: e.target.value },
                })
              }
            />
            <Typography.Text type="secondary">
              {text("支持格式：", "Supported formats: ")}
              {textExtensions.join(", ")}
            </Typography.Text>
          </div>
        )}
        {preview?.truncated && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 16 }}
            message={text(
              `文件大小 ${formatStorageSize(preview.object.size)}，仅显示前 ${formatStorageSize(textLimit)}，只读。超出部分请下载到本地查看。`,
              `File size ${formatStorageSize(preview.object.size)}. Only the first ${formatStorageSize(textLimit)} is shown, read-only. Download to view the rest.`,
            )}
            action={
              <Button
                disabled={
                  !allowed("download", preview.object.key) ||
                  preview.object.size > (info?.maxDownloadBytes || 0)
                }
                onClick={() => service.download(target(preview.object.key))}
              >
                {text("下载", "Download")}
              </Button>
            }
          />
        )}
        {preview && (
          <Suspense fallback={<Spin />}>
            <StorageTextEditor
              filename={preview.object.key}
              value={preview.content}
              en={en}
              truncated={preview.truncated}
              readOnly={
                saving ||
                !!preview.readOnly ||
                !!preview.truncated ||
                !allowed(
                  preview.creating ? "upload" : "edit",
                  preview.object.key,
                ) ||
                !connection?.editable
              }
              onChange={(content) =>
                setPreview((old) => (old ? { ...old, content } : old))
              }
            />
          </Suspense>
        )}
        <Typography.Text type="secondary">
          {formatStorageSize(
            new TextEncoder().encode(preview?.content || "").length,
          )}
        </Typography.Text>
      </Drawer>
      <Modal
        title={text(
          "复制对象（目标不能已存在）",
          "Copy object (destination must not exist)",
        )}
        open={!!copy}
        onCancel={() => setCopy(undefined)}
        confirmLoading={saving}
        onOk={() =>
          copy &&
          void mutate(async () => {
            await service.copy(
              target(copy.key),
              root!.bucket,
              copyKey,
              copy.version,
            );
            setCopy(undefined);
          })
        }
        okButtonProps={{
          disabled:
            !allowed("copy-destination", copyKey) || copyKey === copy?.key,
        }}
      >
        <Input
          aria-label={text("目标对象键", "Destination key")}
          value={copyKey}
          onChange={(e) => setCopyKey(e.target.value)}
        />
      </Modal>
      <Modal
        title={text("上传文件", "Upload file")}
        open={uploadOpen}
        onCancel={() => {
          if (progress !== undefined) uploadController.current?.abort();
          else setUploadOpen(false);
        }}
        onOk={() => void upload()}
        confirmLoading={progress !== undefined}
        okButtonProps={{ disabled: !file || progress !== undefined }}
        cancelText={
          progress !== undefined
            ? text("取消上传", "Cancel upload")
            : text("关闭", "Close")
        }
      >
        <Typography.Paragraph>
          {root?.bucket}/{prefix}
        </Typography.Paragraph>
        <input
          aria-label={text("选择上传文件", "Choose upload file")}
          type="file"
          disabled={progress !== undefined}
          onChange={(e) => setFile(e.target.files?.[0])}
        />
        <div style={{ marginTop: 16 }}>
          <Checkbox
            checked={resume}
            disabled={progress !== undefined}
            onChange={(e) => setResume(e.target.checked)}
          >
            {text(
              "恢复上次未完成上传（选择相同文件）",
              "Resume unfinished upload (select the same file)",
            )}
          </Checkbox>
        </div>
        <Typography.Paragraph type="secondary">
          {text(
            "默认不覆盖已有对象。分片上传可在插件重建后恢复。",
            "Existing objects are not overwritten. Multipart uploads can resume after plugin replacement.",
          )}
        </Typography.Paragraph>
        {progress !== undefined && <Progress percent={Math.round(progress)} />}
      </Modal>
      <Modal
        title={text("新建文件夹", "New folder")}
        open={folderOpen}
        onCancel={() => setFolderOpen(false)}
        onOk={() => {
          try {
            const key = draftFolderPath(prefix, folderName);
            if (
              !allowed("list", key) ||
              !allowed("upload", key) ||
              !connection?.editable
            )
              throw new Error("access_denied");
            setDraftFolders((items) => [...new Set([...items, key])]);
            setFolderOpen(false);
            navigate(key);
          } catch (e) {
            setFolderError(report(e));
          }
        }}
      >
        <Input
          aria-label={text("文件夹名称", "Folder name")}
          value={folderName}
          onChange={(e) => {
            setFolderName(e.target.value);
            setFolderError("");
          }}
          placeholder="folder/subfolder"
        />
        <Typography.Paragraph type="secondary" style={{ marginTop: 12 }}>
          {text(
            "仅创建当前页面中的临时目录，不写入空对象或占位文件。上传文件或保存文本后目录才会持久化。",
            "Creates a draft directory in this page only, without empty objects or marker files. The directory persists only after uploading a file or saving text.",
          )}
        </Typography.Paragraph>
        {folderError && <Alert type="error" showIcon message={folderError} />}
      </Modal>
      <Modal
        title={text("目录权限", "Prefix permissions")}
        open={grantOpen}
        onCancel={() => setGrantOpen(false)}
        confirmLoading={saving}
        onOk={() =>
          void grantForm
            .validateFields()
            .then((values) =>
              mutate(async () => {
                await service.saveGrant(
                  {
                    userId: values.userId,
                    connection: values.connection,
                    bucket: values.bucket,
                    prefix: values.prefix || "",
                    actions: values.actions,
                  },
                  !!values.confirmRoot,
                );
                setGrantOpen(false);
                await loadPolicies();
                await load();
              }),
            )
            .catch(() => {})
        }
      >
        <Form form={grantForm} layout="vertical">
          <Form.Item
            name="userId"
            label={text("用户", "User")}
            rules={[{ required: true }]}
          >
            <Select
              showSearch
              optionFilterProp="label"
              options={policies.users.map((u) => ({
                value: u.id,
                label: `${u.username} (${u.tenantName || u.tenantId || u.role})${u.storageEnabled === false ? text(" · 租户未启用对象存储", " · Storage disabled for tenant") : ""}`,
                disabled: u.storageEnabled === false,
              }))}
            />
          </Form.Item>
          <Form.Item
            name="connection"
            label={text("连接", "Connection")}
            rules={[{ required: true }]}
          >
            <Select
              options={connections.map((c: StorageConnection) => ({
                value: c.id,
                label: c.name,
              }))}
            />
          </Form.Item>
          <Form.Item name="bucket" label="Bucket" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item
            name="prefix"
            label="Prefix"
            help={text(
              "目录前缀须以 / 结尾，例如 team/analytics/",
              "Directory prefixes must end in /, e.g. team/analytics/",
            )}
          >
            <Input />
          </Form.Item>
          <Form.Item
            name="actions"
            label={text("操作权限", "Actions")}
            rules={[{ required: true }]}
          >
            <Checkbox.Group options={[...storageActions]} />
          </Form.Item>
          <Form.Item name="confirmRoot" valuePropName="checked">
            <Checkbox>
              {text(
                "如果 Prefix 为空，确认授权整个 Bucket",
                "If Prefix is empty, confirm access to the entire bucket",
              )}
            </Checkbox>
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
}
