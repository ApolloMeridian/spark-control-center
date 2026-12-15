import { useRefresh } from "../useRefresh";
import { hasPermission } from "../permissions";
import {
  DeleteOutlined,
  EyeOutlined,
  ReloadOutlined,
  SearchOutlined,
  StarFilled,
  StarOutlined,
  StopOutlined,
} from "@ant-design/icons";
import {
  Alert,
  App,
  Button,
  Card,
  Input,
  Modal,
  Progress,
  Select,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import type { ColumnsType, TableProps } from "antd/es/table";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useAuth } from "../auth";
import { ApplicationOperationModal } from "../components/KillModal";
import { PageHeader } from "../components/PageHeader";
import { StatusTag } from "../components/StatusTag";
import { useI18n } from "../i18n";
import { operationsService } from "../service";
import { runtimeConfig } from "../runtimeConfig";
import type { OperationAudit, BatchActionItem, SparkApplication } from "../types";
import {
  canDelete,
  canKill,
  formatCpu,
  formatDuration,
  formatMemory,
  formatTimestamp,
  isKillableState,
  isTerminalState,
  sumResources,
} from "../utils";
import { useApplicationEvents } from "../useApplicationEvents";

import { useNamespace } from "../useNamespace";
export function ApplicationsPage() {
  const { namespace: scopeNamespace, setNamespace } = useNamespace();
  const { t, locale } = useI18n();
  const en = locale === "en-US";
  const { session } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const { message } = App.useApp();
  const query = useMemo(() => new URLSearchParams(location.search), [location.search]);
  const [apps, setApps] = useState<SparkApplication[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [keyword, setKeyword] = useState(query.get("keyword") || "");
  const [state, setState] = useState(query.get("state") || undefined);
  const [scope, setScope] = useState(query.get("scope") || undefined);
  const namespace = scopeNamespace;
  const [outcomes, setOutcomes] = useState<OperationAudit[]>();
  const batchKill =
    runtimeConfig.features.batchOperations &&
    runtimeConfig.features.kill &&
    hasPermission(session, "kill");
  const batchDelete =
    runtimeConfig.features.batchOperations &&
    runtimeConfig.features.delete &&
    hasPermission(session, "delete");
  const [favorite, setFavoriteFilter] = useState(query.get("favorite") === "true");
  const [page, setPage] = useState(Number(query.get("page") || 1));
  const [pageSize, setPageSize] = useState(Number(query.get("pageSize") || 20));
  const [sort, setSort] = useState(query.get("sort") || "createdAt");
  const [direction, setDirection] = useState<"asc" | "desc">(
    (query.get("direction") as "asc" | "desc") || "desc",
  );
  const [favorites, setFavorites] = useState<Set<string>>(new Set());
  const [selected, setSelected] = useState<SparkApplication[]>([]);
  const [target, setTarget] = useState<{
    application: SparkApplication;
    operation: "kill" | "delete";
  }>();
  const [batch, setBatch] = useState<{
    operation: "kill" | "delete";
    preview: BatchActionItem[];
    reason: string;
    executing?: boolean;
  }>();
  const filters = useMemo(
    () => ({
      keyword: keyword.trim() || undefined,
      state,
      namespace,
      scope,
      from: scope && scope !== "live" ? query.get("from") || undefined : undefined,
      to: scope && scope !== "live" ? query.get("to") || undefined : undefined,
      favorite: favorite || undefined,
      page,
      pageSize,
      sort: sort as "createdAt",
      direction,
    }),
    [keyword, state, namespace, scope, query, favorite, page, pageSize, sort, direction],
  );
  const syncURL = useCallback(() => {
    const next = new URLSearchParams();
    Object.entries(filters).forEach(([key, value]) => {
      if (value !== undefined && value !== "" && !(key === "page" && value === 1))
        next.set(key, String(value));
    });
    if (next.toString() !== location.search.slice(1))
      navigate({ search: next.toString() }, { replace: true });
  }, [filters, navigate, location.search]);
  const fetchPage = useCallback(
    () => Promise.all([operationsService.listApplications(filters), operationsService.listFavorites()]),
    [filters],
  );
  const load = useRefresh(
    fetchPage,
    ([result, starred]) => {
      setApps(result.items);
      setTotal(result.total);
      setFavorites(new Set(starred.map((x) => x.namespace + "/" + x.application)));
      setLoading(false);
      setError("");
    },
    (err) => {
      setLoading(false);
      setError(err);
    },
    180,
  );
  useEffect(() => {
    setSelected([]);
    setLoading(true);
    const timer = setTimeout(syncURL, 150);
    return () => clearTimeout(timer);
  }, [syncURL]);
  useEffect(() => {
    if (!query.has("page")) setPage(1);
  }, [namespace]);
  useApplicationEvents(load, namespace);
  const toggleFavorite = async (row: SparkApplication) => {
    const key = `${row.namespace}/${row.id}`;
    const legacy = `${row.namespace}/${row.name}`;
    await operationsService.setFavorite(
      row.namespace,
      favorites.has(legacy) ? row.name : row.id,
      !(favorites.has(key) || favorites.has(legacy)),
    );
    void load();
  };
  const openBatch = async (operation: "kill" | "delete") => {
    try {
      const preview = await operationsService.batchPreview(
        operation,
        selected.map(({ namespace, name, id }) => ({ namespace, name, uid: id })),
      );
      setBatch({ operation, preview, reason: "" });
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
    }
  };
  const executeBatch = async () => {
    if (!batch) return;
    setBatch({ ...batch, executing: true });
    try {
      const result = await operationsService.batchExecute(
        batch.operation,
        batch.preview
          .filter((x) => x.allowed)
          .map(({ namespace, name, uid }) => ({ namespace, name, uid })),
        batch.reason,
      );
      setOutcomes(result.items);
      setBatch(undefined);
      setSelected([]);
      void load();
    } catch (e) {
      message.error(e instanceof Error ? e.message : String(e));
      setBatch({ ...batch, executing: false });
    }
  };
  const columns: ColumnsType<SparkApplication> = [
    {
      title: "",
      width: 44,
      fixed: "left",
      render: (_, row) => (
        <Button
          type="text"
          aria-label="favorite"
          icon={
            favorites.has(`${row.namespace}/${row.id}`) ||
            favorites.has(`${row.namespace}/${row.name}`) ? (
              <StarFilled style={{ color: "#f5b301" }} />
            ) : (
              <StarOutlined />
            )
          }
          onClick={() => void toggleFavorite(row)}
        />
      ),
    },
    {
      title: t("application"),
      dataIndex: "name",
      width: 230,
      sorter: true,
      render: (value, row) => (
        <div className="app-cell">
          <span className="spark-mini-mark">S</span>
          <span>
            <Typography.Link
              href={`/applications/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.id)}`}
              onClick={(event) => {
                event.preventDefault();
                navigate(
                  `/applications/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.id)}`,
                );
              }}
            >
              {value}
            </Typography.Link>
            <small>
              {row.namespace}
              {row.historical ? (en ? " · Archived" : " · 历史记录") : ""}
            </small>
          </span>
        </div>
      ),
    },
    { title: t("owner"), dataIndex: "owner", width: 105, sorter: true },
    {
      title: t("status"),
      dataIndex: "state",
      width: 150,
      sorter: true,
      render: (value) => <StatusTag state={value} />,
    },
    { title: t("duration"), width: 100, render: (_, row) => formatDuration(row) },
    {
      title: t("createdAt"),
      dataIndex: "createdAt",
      width: 165,
      sorter: true,
      render: (value) => formatTimestamp(value),
    },
    {
      title: t("finishedAt"),
      dataIndex: "finishedAt",
      width: 165,
      sorter: true,
      render: (value) => (value ? formatTimestamp(value) : "—"),
    },
    {
      title: t("driver"),
      width: 125,
      render: (_, row) => (
        <div className="resource-cell">
          <b>{formatCpu(row.driver.request.cpu)}</b>
          <small>{formatMemory(row.driver.request.memoryGiB)}</small>
        </div>
      ),
    },
    {
      title: t("executors"),
      width: 105,
      align: "center",
      render: (_, row) => <b>{row.executors.length}</b>,
    },
    {
      title: `${t("cpu")} · ${en ? "used/request" : "使用/申请"}`,
      width: 190,
      render: (_, row) => {
        const value = sumResources(row);
        const percent = value.requested.cpu
          ? Math.min(100, Math.round((value.used.cpu / value.requested.cpu) * 100))
          : 0;
        return (
          <div className="table-progress">
            <span>
              {formatCpu(value.used.cpu)} / {formatCpu(value.requested.cpu)}
            </span>
            <Progress size="small" percent={percent} showInfo={false} />
          </div>
        );
      },
    },
    {
      title: `${t("memory")} · ${en ? "used/request" : "使用/申请"}`,
      width: 205,
      render: (_, row) => {
        const value = sumResources(row);
        const percent = value.requested.memoryGiB
          ? Math.min(100, Math.round((value.used.memoryGiB / value.requested.memoryGiB) * 100))
          : 0;
        return (
          <div className="table-progress">
            <span>
              {formatMemory(value.used.memoryGiB)} / {formatMemory(value.requested.memoryGiB)}
            </span>
            <Progress size="small" percent={percent} showInfo={false} strokeColor="#7a58e8" />
          </div>
        );
      },
    },
    {
      title: t("action"),
      key: "action",
      width: 130,
      fixed: "right",
      render: (_, row) => (
        <Space>
          <Tooltip title={t("details")}>
            <Button
              size="small"
              type="text"
              icon={<EyeOutlined />}
              onClick={() =>
                navigate(
                  `/applications/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.id)}`,
                )
              }
            />
          </Tooltip>
          {runtimeConfig.features.kill && !row.historical && isKillableState(row.state) && (
            <Button
              aria-label="kill"
              size="small"
              danger
              type="text"
              disabled={!canKill(session ?? "viewer")}
              icon={<StopOutlined />}
              onClick={() => setTarget({ application: row, operation: "kill" })}
            />
          )}
          {runtimeConfig.features.delete && (row.historical || isTerminalState(row.state)) && (
            <Tooltip title={row.historical ? t("purgeHistory") : t("delete")}>
              <span>
                <Button
                  aria-label={row.historical ? t("purgeHistory") : "delete"}
                  size="small"
                  danger
                  type="text"
                  disabled={
                    !canDelete(session ?? "viewer") || (row.historical && session?.role !== "admin")
                  }
                  icon={<DeleteOutlined />}
                  onClick={() => setTarget({ application: row, operation: "delete" })}
                />
              </span>
            </Tooltip>
          )}
        </Space>
      ),
    },
  ];
  const onChange: TableProps<SparkApplication>["onChange"] = (pagination, _tableFilters, sorter) => {
    setPage(pagination.current || 1);
    setPageSize(pagination.pageSize || 20);
    const value = Array.isArray(sorter) ? sorter[0] : sorter;
    if (value?.field) {
      setSort(String(value.field));
      setDirection(value.order === "ascend" ? "asc" : "desc");
    }
  };
  return (
    <>
      <PageHeader
        title={t("applications")}
        subtitle={en ? `${total} matching applications` : `${total} 个匹配作业`}
        extra={
          <Button icon={<ReloadOutlined />} onClick={load}>
            {t("refresh")}
          </Button>
        }
      />
      {scope && (
        <Tag
          color="blue"
          closable
          onClose={() => {
            setScope(undefined);
            setPage(1);
          }}
        >
          {scope === "live"
            ? en
              ? "Live only"
              : "仅集群现存"
            : (scope === "failed" ? t("historicalFailed") : t("historicalSubmitted")) +
              " · " +
              formatTimestamp(filters.from) +
              " – " +
              formatTimestamp(filters.to)}
        </Tag>
      )}
      <Card className="filter-card">
        <div className="filter-bar">
          <Input
            allowClear
            value={keyword}
            onChange={(e) => {
              setKeyword(e.target.value);
              setPage(1);
            }}
            prefix={<SearchOutlined />}
            placeholder={t("search")}
            className="search-input"
          />
          <Select
            allowClear
            mode="multiple"
            maxTagCount={1}
            value={state?.split(",") ?? []}
            onChange={(v: string[]) => {
              setState(v.join(",") || undefined);
              setPage(1);
            }}
            placeholder={t("status")}
            options={[
              "RUNNING",
              "COMPLETED",
              "FAILED",
              "SUBMISSION_FAILED",
              "PENDING",
              "SUBMITTED",
              "FAILING",
              "UNKNOWN",
              "KILLED",
              "DELETED",
            ].map((value) => ({ value, label: value }))}
          />
          <Select
            allowClear
            value={namespace}
            onChange={(v) => {
              setNamespace(v);
              setPage(1);
            }}
            placeholder={t("namespace")}
            options={(session?.namespaces?.length
              ? session.namespaces
              : runtimeConfig.cluster.namespaces
            ).map((value) => ({ value, label: value }))}
          />
          <Button
            type={favorite ? "primary" : "default"}
            icon={<StarOutlined />}
            onClick={() => {
              setFavoriteFilter(!favorite);
              setPage(1);
            }}
          >
            {en ? "Favorites" : "收藏"}
          </Button>
          <Button
            onClick={() => {
              setKeyword("");
              setState(undefined);
              setScope(undefined);
              setNamespace(undefined);
              setFavoriteFilter(false);
              setPage(1);
              setSort("createdAt");
              setDirection("desc");
            }}
          >
            {t("resetFilters")}
          </Button>
        </div>
      </Card>
      {(batchKill || batchDelete) && selected.length > 0 && (
        <Card size="small">
          <Space wrap>
            <Tag color="blue">{en ? `${selected.length} selected` : `已选择 ${selected.length} 项`}</Tag>
            {selected.length > 50 && <Tag color="error">{en ? "Maximum 50" : "最多 50 项"}</Tag>}
            <Button
              disabled={!batchKill || selected.length > 50}
              danger
              icon={<StopOutlined />}
              onClick={() => void openBatch("kill")}
            >
              {en ? "Batch terminate" : "批量终止"}
            </Button>
            <Button
              disabled={!batchDelete || selected.length > 50}
              danger
              icon={<DeleteOutlined />}
              onClick={() => void openBatch("delete")}
            >
              {en ? "Batch delete" : "批量删除"}
            </Button>
          </Space>
        </Card>
      )}
      {error ? (
        <Alert
          type="error"
          showIcon
          message={error}
          action={<Button onClick={load}>{t("retry")}</Button>}
        />
      ) : (
        <Card className="table-card">
          <Table
            rowKey="id"
            loading={loading}
            dataSource={apps}
            columns={columns}
            onChange={onChange}
            rowSelection={
              batchKill || batchDelete
                ? {
                    selectedRowKeys: selected.map((x) => x.id),
                    getCheckboxProps: (row) => ({ disabled: !!row.historical }),
                    onChange: (_keys, rows) => setSelected(rows),
                  }
                : undefined
            }
            scroll={{ x: 1820 }}
            pagination={{
              current: page,
              pageSize,
              total,
              showSizeChanger: true,
              showTotal: (value) => (en ? value + " applications" : value + " 个作业"),
            }}
          />
        </Card>
      )}
      {target && (
        <ApplicationOperationModal
          application={target.application}
          operation={target.operation}
          open
          onClose={() => setTarget(undefined)}
          onCompleted={() => {
            if (apps.length === 1 && page > 1 && target.application.historical) setPage(page - 1);
            else void load();
          }}
        />
      )}
      <Modal
        title={en ? "Batch results" : "批量操作结果"}
        open={!!outcomes}
        onCancel={() => setOutcomes(undefined)}
        footer={null}
      >
        {outcomes?.map((x) => (
          <p key={x.id}>
            <Tag color={x.result === "SUCCESS" ? "success" : "error"}>{x.result}</Tag>
            {x.namespace}/{x.applicationName} · {x.message}
          </p>
        ))}
      </Modal>
      <Modal
        open={Boolean(batch)}
        title={
          batch?.operation === "kill"
            ? en
              ? "Confirm batch termination"
              : "确认批量终止"
            : en
              ? "Confirm batch deletion"
              : "确认批量删除"
        }
        okButtonProps={{
          danger: true,
          loading: batch?.executing,
          disabled: !batch?.preview.some((x) => x.allowed),
        }}
        onCancel={() => !batch?.executing && setBatch(undefined)}
        onOk={executeBatch}
      >
        <Typography.Paragraph type="secondary">
          {en
            ? "Every item is re-authorized and audited independently by the backend."
            : "后端会逐项重新进行权限检查，并分别写入审计记录。"}
        </Typography.Paragraph>
        {batch?.preview.map((x) => (
          <div key={`${x.namespace}/${x.name}`}>
            <Tag color={x.allowed ? "success" : "error"}>{x.allowed ? "READY" : "BLOCKED"}</Tag>
            {x.namespace}/{x.name} <small>{x.uid}</small>
            {x.reason && <Typography.Text type="secondary"> — {x.reason}</Typography.Text>}
          </div>
        ))}
        <Input.TextArea
          style={{ marginTop: 16 }}
          value={batch?.reason}
          onChange={(e) => batch && setBatch({ ...batch, reason: e.target.value })}
          placeholder={en ? "Operation reason (optional)" : "操作原因（可选）"}
        />
      </Modal>
    </>
  );
}
