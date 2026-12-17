import { DeleteOutlined } from "@ant-design/icons";
import {
  Alert,
  App,
  Button,
  Card,
  DatePicker,
  Descriptions,
  Drawer,
  Input,
  Popconfirm,
  Select,
  Space,
  Table,
  Tabs,
  Tag,
} from "antd";
import { useCallback, useState, useEffect } from "react";
import { useNavigate } from "react-router-dom";
import {
  workflowService as api,
  type BackfillRequest,
  type Workflow,
  type TaskRun,
  type WorkflowRun,
} from "../workflows";
import { WorkflowGraph } from "./WorkflowEditor";
import { formatTimestamp } from "../utils";
import { useRefresh } from "../useRefresh";
import dayjs from "dayjs";
const colors: Record<string, string> = {
  queued: "default",
  running: "blue",
  paused: "orange",
  succeeded: "green",
  failed: "red",
  cancelled: "default",
  skipped: "orange",
  discarded: "default",
  cancelling: "orange",
};
const terminal = (state: string) => ["succeeded", "failed", "cancelled", "discarded"].includes(state);
function Status({ value, en }: { value: string; en: boolean }) {
  const labels: Record<string, string> = {
    queued: "排队",
    running: "运行中",
    paused: "暂停",
    succeeded: "成功",
    failed: "失败",
    cancelled: "已终止",
    skipped: "跳过",
    discarded: "已抛弃",
    cancelling: "终止中",
  };
  return <Tag color={colors[value]}>{en ? value : labels[value] || value}</Tag>;
}

export function WorkflowHistory({
  project,
  flows,
  en,
  admin,
  setSnapshot,
}: {
  project: string;
  flows: Workflow[];
  en: boolean;
  admin: boolean;
  setSnapshot: (value: string) => void;
}) {
  const { message } = App.useApp();
  const navigate = useNavigate();
  const [runs, setRuns] = useState<WorkflowRun[]>([]);
  const [tasks, setTasks] = useState<TaskRun[]>([]);
  const [backfillRequests, setBackfillRequests] = useState<BackfillRequest[]>([]);
  const [filterStatus, setFilterStatus] = useState<string>();
  const [filterFlow, setFilterFlow] = useState<string>();
  const [filterTrigger, setFilterTrigger] = useState<string>();
  const [filterUser, setFilterUser] = useState("");
  const [filterRange, setFilterRange] = useState<[string, string]>();

  const [runDetail, setRunDetail] = useState<WorkflowRun>();
  const [detailId, setDetailId] = useState("");
  const [kind, setKind] = useState("workflow");
  const [page, setPage] = useState(1);
  const [size, setSize] = useState(20);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    setPage(1);
  }, [kind, filterFlow, filterUser, filterStatus, filterTrigger, filterRange, size]);
  const fetchHistory = useCallback(async () => {
    setLoading(true);
    const params = new URLSearchParams({
      page: String(page),
      pageSize: String(size),
      result: filterStatus || "",
      operator: filterUser,
      workflow: filterFlow || "",
      trigger: filterTrigger || "",
      from: filterRange?.[0] || "",
      to: filterRange?.[1] || "",
    });
    if (kind === "backfills") return { backfills: await api.backfills(project) };
    if (kind === "tasks") return { tasks: await api.history<TaskRun>(project, true, params) };
    const [runs, detail] = await Promise.all([
      api.history<WorkflowRun>(project, false, params),
      detailId
        ? api.history<WorkflowRun>(
            project,
            false,
            new URLSearchParams({ id: detailId, page: "1", pageSize: "1" }),
          )
        : undefined,
    ]);
    return { runs, detail };
  }, [
    project,
    kind,
    page,
    size,
    filterFlow,
    filterUser,
    filterStatus,
    filterTrigger,
    filterRange,
    detailId,
  ]);
  const load = useRefresh(
    fetchHistory,
    (data) => {
      setLoading(false);
      setError("");
      if (data.backfills) setBackfillRequests(data.backfills);
      const result = data.tasks ?? data.runs;
      if (result) {
        if (!result.items.length && page > 1) setPage(1);
        setTotal(result.total);
        setTasks(data.tasks?.items ?? []);
        setRuns(data.runs?.items ?? []);
        setRunDetail(data.detail?.items[0]);
      }
    },
    (e) => {
      setLoading(false);
      setError(e);
    },
    180,
  );
  const pagination = {
    current: page,
    pageSize: size,
    total,
    showSizeChanger: true,
    showQuickJumper: true,
    onChange: (p: number, n: number) => {
      setPage(p);
      setSize(n);
    },
  };
  const execute = async (action: () => Promise<unknown>) => {
    try {
      await action();
      load();
    } catch (e) {
      message.error(String(e));
    }
  };
  const taskColumns = [
    {
      title: en ? "Task instance" : "任务实例",
      dataIndex: "name",
      width: 350,
      ellipsis: true,
    },
    {
      title: en ? "Status" : "状态",
      dataIndex: "status",
      width: 110,
      render: (v: string) => <Status value={v} en={en} />,
    },
    { title: en ? "Attempt" : "尝试", dataIndex: "attempt", width: 85 },
    {
      title: "SparkApplication",
      width: 250,
      render: (_: unknown, t: TaskRun) =>
        t.kind === "sql" ? (
          <Button
            type="link"
            disabled={!t.queryId}
            onClick={() => navigate("/sql", { state: { queryId: t.queryId } })}
          >
            SQL · {t.queryId?.slice(0, 8) ?? "—"}
          </Button>
        ) : (
          <Button
            type="link"
            title={t.applicationName}
            style={{ maxWidth: "100%" }}
            onClick={() =>
              navigate(
                `/applications/${encodeURIComponent(t.namespace)}/${encodeURIComponent(t.applicationUid ? "uid:" + t.applicationUid : t.applicationName)}`,
              )
            }
          >
            <span
              style={{
                overflow: "hidden",
                textOverflow: "ellipsis",
                whiteSpace: "nowrap",
              }}
            >
              {t.applicationName}
            </span>
          </Button>
        ),
    },
    {
      title: en ? "Started" : "开始时间",
      dataIndex: "startedAt",
      width: 175,
      render: (v: string) => formatTimestamp(v),
    },
    {
      title: en ? "Finished" : "完成时间",
      dataIndex: "finishedAt",
      width: 175,
      render: (v: string) => formatTimestamp(v),
    },
    {
      title: en ? "Message" : "消息",
      dataIndex: "message",
      width: 230,
      ellipsis: true,
    },
  ];
  const histories = (
    <>
      {kind !== "backfills" && (
        <Space wrap className="workflow-history-filters">
          <Select
            allowClear
            placeholder={en ? "Workflow" : "工作流"}
            value={filterFlow}
            onChange={setFilterFlow}
            style={{ width: 180 }}
            options={flows.map((f) => ({ value: f.id, label: f.name }))}
          />
          <Select
            allowClear
            placeholder={en ? "Status" : "状态"}
            value={filterStatus}
            onChange={setFilterStatus}
            style={{ width: 150 }}
            options={Object.keys(colors).map((value) => ({
              value,
              label: value,
            }))}
          />
          <Select
            allowClear
            placeholder={en ? "Trigger" : "触发来源"}
            value={filterTrigger}
            onChange={setFilterTrigger}
            style={{ width: 140 }}
            options={["manual", "schedule", "backfill"].map((value) => ({
              value,
              label: value,
            }))}
          />
          <Input
            placeholder={en ? "Operator" : "操作人"}
            value={filterUser}
            onChange={(e) => setFilterUser(e.target.value)}
            style={{ width: 150 }}
          />
          <DatePicker.RangePicker
            value={filterRange ? [dayjs(filterRange[0]), dayjs(filterRange[1])] : null}
            showTime
            onChange={(values) =>
              setFilterRange(
                values?.[0] && values[1]
                  ? [values[0].toISOString(), values[1].toISOString()]
                  : undefined,
              )
            }
          />
          <Button
            onClick={() => {
              setFilterFlow(undefined);
              setFilterStatus(undefined);
              setFilterTrigger(undefined);
              setFilterUser("");
              setFilterRange(undefined);
            }}
          >
            {en ? "Reset" : "重置"}
          </Button>
        </Space>
      )}
      <Tabs
        activeKey={kind}
        onChange={setKind}
        items={[
          {
            key: "backfills",
            label: en ? "Backfill requests" : "补数请求",
            children: (
              <>
                <Alert
                  type="info"
                  showIcon
                  message={
                    en
                      ? "The whole range is persisted and generated in batches. Cancel stops future generation only; existing instances remain in execution history."
                      : "整个范围持久化后分批生成实例。取消只停止后续生成，已生成的实例仍保留在执行历史中。"
                  }
                />
                <Table
                  rowKey="id"
                  dataSource={backfillRequests}
                  loading={loading}
                  scroll={{ x: 1100 }}
                  pagination={{ pageSize: 10 }}
                  columns={[
                    {
                      title: en ? "Workflow" : "工作流",
                      dataIndex: "workflowName",
                      width: 200,
                    },
                    {
                      title: en ? "Version" : "版本",
                      dataIndex: "version",
                      render: (v) => `v${v}`,
                      width: 80,
                    },
                    {
                      title: en ? "Status" : "状态",
                      dataIndex: "status",
                      render: (v) => (
                        <Tag>
                          {en
                            ? v
                            : (
                                {
                                  queued: "排队",
                                  completed: "生成完成",
                                  blocked: "已阻断",
                                  failed: "已失败",
                                  cancelled: "已取消",
                                } as Record<string, string>
                              )[v] || v}
                        </Tag>
                      ),
                      width: 120,
                    },
                    {
                      title: en ? "Created instances" : "已生成实例",
                      dataIndex: "createdCount",
                      width: 120,
                    },
                    { title: "Cron", dataIndex: "cron", width: 150 },
                    {
                      title: en ? "Order" : "顺序",
                      dataIndex: "direction",
                      width: 100,
                      render: (v) => (en ? v : v === "backward" ? "倒序" : "正序"),
                    },
                    {
                      title: en ? "On failure" : "失败策略",
                      dataIndex: "failurePolicy",
                      width: 140,
                      render: (v) => (en ? v : v === "continue" ? "继续补数" : "停止补数"),
                    },
                    {
                      title: en ? "Next logical time" : "下个基准时间",
                      render: (_, b) => (b.status === "queued" ? formatTimestamp(b.nextAt) : "—"),
                      width: 180,
                    },
                    {
                      title: en ? "End" : "结束",
                      dataIndex: "endsAt",
                      render: (v) => formatTimestamp(v),
                      width: 180,
                    },
                    {
                      title: en ? "Error" : "错误",
                      dataIndex: "error",
                      width: 220,
                    },
                    {
                      title: en ? "Actions" : "操作",
                      width: 120,
                      fixed: "right",
                      render: (_, b) =>
                        admin && (
                          <Popconfirm
                            title={en ? "Stop generating remaining instances?" : "停止生成剩余实例？"}
                            onConfirm={() => execute(() => api.cancelBackfill(project, b.id))}
                          >
                            <Button
                              danger
                              size="small"
                              disabled={!["queued", "blocked"].includes(b.status)}
                            >
                              {en ? "Cancel" : "取消"}
                            </Button>
                          </Popconfirm>
                        ),
                    },
                  ]}
                />
              </>
            ),
          },
          {
            key: "workflow",
            label: en ? "Workflow execution history" : "工作流执行历史",
            children: (
              <Table
                rowKey="id"
                dataSource={runs}
                loading={loading}
                scroll={{ x: 1250 }}
                pagination={pagination}
                columns={[
                  {
                    title: en ? "Workflow instance" : "工作流实例",
                    dataIndex: "name",
                    width: 310,
                    ellipsis: true,
                    render: (v: string, r: WorkflowRun) => (
                      <Button type="link" onClick={() => setDetailId(r.id)}>
                        {v}
                      </Button>
                    ),
                  },
                  {
                    title: en ? "Status" : "状态",
                    dataIndex: "status",
                    width: 110,
                    render: (v: string) => <Status value={v} en={en} />,
                  },
                  {
                    title: en ? "Version" : "版本",
                    dataIndex: "version",
                    width: 80,
                    render: (v: number) => `v${v}`,
                  },
                  {
                    title: en ? "Trigger" : "触发来源",
                    dataIndex: "trigger",
                    width: 100,
                  },
                  {
                    title: en ? "Logical time" : "基准时间",
                    dataIndex: "scheduledAt",
                    width: 175,
                    render: (v: string) => formatTimestamp(v),
                  },
                  {
                    title: en ? "Created" : "创建时间",
                    dataIndex: "createdAt",
                    width: 175,
                    render: (v: string) => formatTimestamp(v),
                  },
                  {
                    title: en ? "Operator" : "操作人",
                    dataIndex: "createdBy",
                    width: 120,
                  },
                  {
                    title: en ? "Actions" : "操作",
                    fixed: "right",
                    width: 210,
                    render: (_: unknown, r: WorkflowRun) =>
                      admin && (
                        <Space wrap size={4}>
                          {!terminal(r.status) && r.status !== "cancelling" && (
                            <>
                              <Button
                                size="small"
                                onClick={() =>
                                  execute(() =>
                                    api.runAction(
                                      project,
                                      r.id,
                                      r.status === "paused" ? "resume" : "pause",
                                    ),
                                  )
                                }
                              >
                                {r.status === "paused"
                                  ? en
                                    ? "Resume"
                                    : "恢复"
                                  : en
                                    ? "Pause"
                                    : "暂停"}
                              </Button>
                              <Popconfirm
                                title={
                                  en
                                    ? "Cancel this execution and stop its tasks?"
                                    : "终止此实例及其运行中的任务？"
                                }
                                onConfirm={() => execute(() => api.runAction(project, r.id, "cancel"))}
                              >
                                <Button size="small" danger>
                                  {en ? "Cancel" : "终止"}
                                </Button>
                              </Popconfirm>
                            </>
                          )}
                          {r.status === "failed" && (
                            <Button
                              size="small"
                              onClick={() => execute(() => api.runAction(project, r.id, "rerun_failed"))}
                            >
                              {en ? "Rerun failed" : "重跑失败节点"}
                            </Button>
                          )}
                          {terminal(r.status) && (
                            <Popconfirm
                              title={
                                en
                                  ? "Delete execution history? SparkApplications are retained."
                                  : "删除执行历史？SparkApplication 将保留。"
                              }
                              onConfirm={() => execute(() => api.runAction(project, r.id, "delete"))}
                            >
                              <Button size="small" danger icon={<DeleteOutlined />} />
                            </Popconfirm>
                          )}
                        </Space>
                      ),
                  },
                ]}
              />
            ),
          },
          {
            key: "tasks",
            label: en ? "Task execution history" : "任务执行历史",
            children: (
              <Table
                rowKey="id"
                dataSource={tasks}
                loading={loading}
                columns={taskColumns}
                scroll={{ x: 1300 }}
                pagination={pagination}
              />
            ),
          },
        ]}
      />
    </>
  );
  return (
    <>
      {error && <Alert type="error" message={error} />}
      {histories}
      <Drawer
        open={Boolean(runDetail)}
        width="min(1250px, 96vw)"
        title={runDetail?.name}
        onClose={() => {
          setDetailId("");
          setRunDetail(undefined);
        }}
      >
        {runDetail && (
          <>
            <Descriptions
              column={3}
              items={[
                {
                  key: "state",
                  label: en ? "Status" : "状态",
                  children: <Status value={runDetail.status} en={en} />,
                },
                {
                  key: "version",
                  label: en ? "Frozen version" : "冻结版本",
                  children: `v${runDetail.version}`,
                },
                {
                  key: "time",
                  label: en ? "Logical time" : "基准时间",
                  children: formatTimestamp(runDetail.scheduledAt),
                },
                {
                  key: "start",
                  label: en ? "Started" : "开始",
                  children: formatTimestamp(runDetail.startedAt),
                },
                {
                  key: "end",
                  label: en ? "Finished" : "完成",
                  children: formatTimestamp(runDetail.finishedAt),
                },
                {
                  key: "user",
                  label: en ? "Operator" : "操作人",
                  children: runDetail.createdBy,
                },
              ]}
            />
            {runDetail.message && <Alert type="warning" message={runDetail.message} />}
            <Card size="small" style={{ margin: "16px 0" }}>
              <WorkflowGraph
                nodes={runDetail.snapshot.nodes}
                en={en}
                onSelect={(id) => {
                  const task = runDetail.tasks.find((t) => t.nodeId === id);
                  if (task) setSnapshot(task.manifest);
                }}
              />
            </Card>
            <Table
              rowKey="id"
              dataSource={runDetail.tasks}
              columns={taskColumns}
              scroll={{ x: 1300 }}
              pagination={false}
            />
          </>
        )}
      </Drawer>
    </>
  );
}
