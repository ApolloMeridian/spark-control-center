import { CopyOutlined, DownloadOutlined, FileTextOutlined, ReloadOutlined } from "@ant-design/icons";
import {
  Alert,
  App,
  Button,
  Card,
  Col,
  DatePicker,
  Empty,
  Progress,
  Row,
  Segmented,
  Space,
  Spin,
  Table,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import ReactECharts from "echarts-for-react";
import type { Dayjs } from "dayjs";
import { useCallback, useEffect, useMemo, useState } from "react";
import { ExecutorLogsDrawer } from "../components/ExecutorLogsDrawer";
import { DriverLogsPanel } from "../components/DriverLogsPanel";
import { useI18n } from "../i18n";
import { sparkService } from "../service";
import { runtimeConfig } from "../runtimeConfig";
import type { ExecutorPod, KubernetesEvent, SparkApplication } from "../types";
import {
  displayNow,
  displayTime,
  formatCpu,
  formatMemory,
  formatTimestamp,
  sumResources,
} from "../utils";

export function ResourceSummary({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const totals = sumResources(app);
  const rows = [
    {
      label: "Driver CPU",
      request: formatCpu(app.driver.request.cpu),
      current: formatCpu(app.driver.current?.cpu),
      peak: formatCpu(app.driver.peak?.cpu),
      color: "#2868f0",
    },
    {
      label: "Driver memory",
      request: formatMemory(app.driver.request.memoryGiB),
      current: formatMemory(app.driver.current?.memoryGiB),
      peak: formatMemory(app.driver.peak?.memoryGiB),
      color: "#7a58e8",
    },
    {
      label: "Executor CPU",
      request: formatCpu(totals.requested.cpu - app.driver.request.cpu),
      current: formatCpu(totals.used.cpu - (app.driver.current?.cpu ?? 0)),
      peak: formatCpu(app.executors.reduce((s, e) => s + (e.resources.peak?.cpu ?? 0), 0)),
      color: "#2868f0",
    },
    {
      label: "Executor memory",
      request: formatMemory(totals.requested.memoryGiB - app.driver.request.memoryGiB),
      current: formatMemory(totals.used.memoryGiB - (app.driver.current?.memoryGiB ?? 0)),
      peak: formatMemory(app.executors.reduce((s, e) => s + (e.resources.peak?.memoryGiB ?? 0), 0)),
      color: "#7a58e8",
    },
  ];
  return (
    <Card className="panel-card resource-summary-card" title={t("resources")}>
      <div className="resource-summary-head">
        <span>Component</span>
        <span>{t("request")}</span>
        <span>{t("current")}</span>
        <span>{t("peak")}</span>
      </div>
      {rows.map((row) => (
        <div className="resource-summary-row" key={row.label}>
          <b>{row.label}</b>
          <span>{row.request}</span>
          <span>{row.current}</span>
          <span>{row.peak}</span>
          <i style={{ background: row.color }} />
        </div>
      ))}
    </Card>
  );
}

export function ResourcesTab({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const [metric, setMetric] = useState<"cpu" | "memoryGiB">("cpu");
  const [range, setRange] = useState<[Dayjs, Dayjs]>(() => {
    if (app.metrics.length) {
      return [
        displayTime(app.metrics[0].time).subtract(1, "minute"),
        displayTime(app.metrics[app.metrics.length - 1].time).add(1, "minute"),
      ];
    }
    const end = app.finishedAt ? displayTime(app.finishedAt).add(5, "minute") : displayNow();
    const lifecycleStart = displayTime(app.startedAt ?? app.createdAt).subtract(5, "minute");
    const oneHourStart = end.subtract(1, "hour");
    return [lifecycleStart.isAfter(oneHourStart) ? lifecycleStart : oneHourStart, end];
  });
  const [points, setPoints] = useState(app.metrics);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      setPoints(
        await sparkService.getApplicationMetrics(
          app.namespace,
          app.id,
          range[0].toISOString(),
          range[1].toISOString(),
        ),
      );
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : t("metricsLoadFailed"));
    } finally {
      setLoading(false);
    }
  }, [app.id, app.namespace, range, t]);
  useEffect(() => {
    void load();
  }, []); // The keyed application page supplies the initial job-aware time window.
  const option = useMemo(
    () => ({
      animation: false,
      tooltip: { trigger: "axis" },
      grid: { top: 28, left: 52, right: 24, bottom: 42 },
      xAxis: {
        type: "category",
        boundaryGap: false,
        data: points.map((p) => formatTimestamp(p.time, "MM-DD HH:mm:ss")),
        axisLine: { lineStyle: { color: "#dce2eb" } },
        axisLabel: { color: "#7d8799" },
      },
      yAxis: {
        type: "value",
        name: metric === "cpu" ? "cores" : "GiB",
        splitLine: { lineStyle: { color: "#edf1f6" } },
      },
      series: [
        {
          name: metric === "cpu" ? "CPU used" : "Memory used",
          type: "line",
          smooth: true,
          showSymbol: false,
          data: points.map((p) => p[metric]),
          lineStyle: { width: 3, color: metric === "cpu" ? "#2868f0" : "#7a58e8" },
          areaStyle: { color: metric === "cpu" ? "rgba(40,104,240,.11)" : "rgba(122,88,232,.11)" },
        },
      ],
    }),
    [metric, points],
  );
  const lifecycleEnd = app.finishedAt ? displayTime(app.finishedAt).add(5, "minute") : displayNow();
  const lifecycleStart = displayTime(app.startedAt ?? app.createdAt).subtract(5, "minute");
  return (
    <div className="tab-stack">
      <ResourceSummary app={app} />
      <Card className="panel-card" title={t("historicalUsage")}>
        <div className="metrics-toolbar">
          <DatePicker.RangePicker
            aria-label={t("metricsRange")}
            showTime
            allowClear={false}
            value={range}
            presets={[
              { label: "15m", value: [displayNow().subtract(15, "minute"), displayNow()] },
              { label: "1h", value: [displayNow().subtract(1, "hour"), displayNow()] },
              { label: "6h", value: [displayNow().subtract(6, "hour"), displayNow()] },
              { label: "24h", value: [displayNow().subtract(24, "hour"), displayNow()] },
              { label: t("duration"), value: [lifecycleStart, lifecycleEnd] },
            ]}
            onChange={(value) => {
              if (value?.[0] && value[1]) setRange([value[0], value[1]]);
            }}
          />
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>
            {t("queryMetrics")}
          </Button>
          <Segmented
            value={metric}
            onChange={(value) => setMetric(value as "cpu" | "memoryGiB")}
            options={[
              { value: "cpu", label: "CPU" },
              { value: "memoryGiB", label: "Memory" },
            ]}
          />
        </div>
        {error && <Alert className="detail-alert" type="error" showIcon message={error} />}
        {loading ? (
          <div className="drawer-loading">
            <Spin />
          </div>
        ) : points.length ? (
          <ReactECharts option={option} style={{ height: 310 }} />
        ) : (
          <Empty description={t("noMetrics")} />
        )}
      </Card>
    </div>
  );
}

export function ExecutorsTab({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const [logTarget, setLogTarget] = useState<ExecutorPod>();
  const columns: ColumnsType<ExecutorPod> = [
    {
      title: "Pod",
      dataIndex: "name",
      width: 260,
      render: (value) => <Typography.Text copyable={{ text: value }}>{value}</Typography.Text>,
    },
    {
      title: t("status"),
      dataIndex: "state",
      width: 125,
      render: (value, row) => (
        <Tooltip
          title={
            row.rawState && row.rawState !== value
              ? `Spark Operator raw state: ${row.rawState}`
              : undefined
          }
        >
          <Tag
            color={
              value === "RUNNING"
                ? "success"
                : value === "PENDING"
                  ? "warning"
                  : value === "FAILED"
                    ? "error"
                    : value === "TERMINATED"
                      ? "default"
                      : "blue"
            }
          >
            {value}
          </Tag>
        </Tooltip>
      ),
    },
    {
      title: t("cpu"),
      width: 180,
      render: (_, row) => (
        <div className="table-progress">
          <span>
            {formatCpu(row.resources.current?.cpu)} / {formatCpu(row.resources.request.cpu)}
          </span>
          <Progress
            size="small"
            percent={Math.round(((row.resources.current?.cpu ?? 0) / row.resources.request.cpu) * 100)}
            showInfo={false}
          />
        </div>
      ),
    },
    {
      title: t("memory"),
      width: 190,
      render: (_, row) => (
        <div className="table-progress">
          <span>
            {formatMemory(row.resources.current?.memoryGiB)} /{" "}
            {formatMemory(row.resources.request.memoryGiB)}
          </span>
          <Progress
            size="small"
            percent={Math.round(
              ((row.resources.current?.memoryGiB ?? 0) / row.resources.request.memoryGiB) * 100,
            )}
            showInfo={false}
            strokeColor="#7a58e8"
          />
        </div>
      ),
    },
    {
      title: t("node"),
      dataIndex: "node",
      width: 165,
      render: (value) => value ?? <Typography.Text type="warning">Unscheduled</Typography.Text>,
    },
    {
      title: t("nodePool"),
      dataIndex: "nodePool",
      width: 110,
      render: (value) =>
        value ? <Tag color={value === "autoscale" ? "green" : "blue"}>{value}</Tag> : "—",
    },
    { title: t("restarts"), dataIndex: "restarts", align: "center", width: 90 },
    ...(runtimeConfig.features.executorLogs
      ? [
          {
            title: t("executorLogs"),
            key: "logs",
            fixed: "right" as const,
            width: 105,
            align: "center" as const,
            render: (_: unknown, row: ExecutorPod) => (
              <Tooltip title={t("viewExecutorLogs")}>
                <Button
                  aria-label={t("viewExecutorLogs")}
                  type="text"
                  size="small"
                  icon={<FileTextOutlined />}
                  onClick={() => setLogTarget(row)}
                />
              </Tooltip>
            ),
          },
        ]
      : []),
  ];
  return (
    <>
      <Card className="panel-card no-padding">
        <Table
          rowKey="name"
          columns={columns}
          dataSource={app.executors}
          pagination={false}
          scroll={{ x: 1240 }}
        />
      </Card>
      {logTarget && (
        <ExecutorLogsDrawer
          key={logTarget.name}
          application={app}
          executor={logTarget}
          onClose={() => setLogTarget(undefined)}
        />
      )}
    </>
  );
}

export function SchedulingTab({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const baseline = app.executors.filter((e) => e.nodePool === "baseline" && e.node).length;
  const autoscale = app.executors.filter((e) => e.nodePool === "autoscale" && e.node).length;
  const total = Math.max(1, baseline + autoscale);
  return (
    <Row gutter={[16, 16]}>
      <Col xs={24} lg={10}>
        <Card className="panel-card" title={t("scheduling")}>
          <div className="driver-location">
            <small>DRIVER</small>
            <b>{app.driverPod}</b>
            <span>{app.driverNode ?? "Unscheduled"}</span>
            <Tag color="blue">{app.driverNodePool ?? "pending"}</Tag>
          </div>
          <div className="pool-row">
            <span>
              <i className="pool-dot baseline" />
              Baseline pool
            </span>
            <b>{baseline} executors</b>
          </div>
          <Progress
            percent={Math.round((baseline / total) * 100)}
            showInfo={false}
            strokeColor="#2868f0"
          />
          <div className="pool-row">
            <span>
              <i className="pool-dot autoscale" />
              Autoscale pool
            </span>
            <b>{autoscale} executors</b>
          </div>
          <Progress
            percent={Math.round((autoscale / total) * 100)}
            showInfo={false}
            strokeColor="#12a878"
          />
        </Card>
      </Col>
      <Col xs={24} lg={14}>
        <Card className="panel-card" title="Scheduler diagnosis">
          {app.pendingReason ? (
            <Alert type="warning" showIcon message="FailedScheduling" description={app.pendingReason} />
          ) : (
            <Alert
              type="success"
              showIcon
              message="All requested pods are scheduled"
              description="The driver and all executors have an assigned Kubernetes node."
            />
          )}
          <div className="node-list">
            {app.executors.map((executor) => (
              <div key={executor.name}>
                <span className={`node-state ${executor.node ? "ok" : "pending"}`} />
                <b>{executor.name.replace(`${app.name}-`, "")}</b>
                <span>{executor.node ?? "Waiting for node"}</span>
                <Tag>{executor.nodePool ?? "pending"}</Tag>
              </div>
            ))}
          </div>
        </Card>
      </Col>
    </Row>
  );
}

export function LogsTab({ app }: { app: SparkApplication }) {
  return <DriverLogsPanel app={app} />;
}

export function EventsTab({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const columns: ColumnsType<KubernetesEvent> = [
    {
      title: "Type",
      dataIndex: "type",
      width: 110,
      render: (v) => <Tag color={v === "Warning" ? "warning" : "blue"}>{v}</Tag>,
    },
    { title: "Reason", dataIndex: "reason", width: 160 },
    { title: t("message"), dataIndex: "message" },
    { title: "Source", dataIndex: "source", width: 180 },
    { title: "Count", dataIndex: "count", width: 80, align: "center" },
    { title: t("timestamp"), dataIndex: "timestamp", width: 180, render: (v) => formatTimestamp(v) },
  ];
  return (
    <Card className="panel-card no-padding">
      <Table
        rowKey="id"
        columns={columns}
        dataSource={app.events}
        pagination={false}
        scroll={{ x: 1050 }}
      />
    </Card>
  );
}

export function YamlTab({ app }: { app: SparkApplication }) {
  const { t } = useI18n();
  const { message } = App.useApp();
  const copy = async () => {
    await navigator.clipboard.writeText(app.yaml);
    message.success(t("copied"));
  };
  return (
    <Card
      className="panel-card code-card"
      title={`${app.namespace}/${app.name}`}
      extra={
        <Space>
          <Button icon={<CopyOutlined />} onClick={copy}>
            {t("copy")}
          </Button>
          <Button
            icon={<DownloadOutlined />}
            onClick={() => {
              const a = document.createElement("a");
              a.href = URL.createObjectURL(new Blob([app.yaml], { type: "text/yaml" }));
              a.download = `${app.name}.yaml`;
              a.click();
              URL.revokeObjectURL(a.href);
            }}
          >
            Download
          </Button>
        </Space>
      }
    >
      <pre>{app.yaml}</pre>
    </Card>
  );
}
