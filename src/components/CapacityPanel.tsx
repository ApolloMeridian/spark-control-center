import { useState, useEffect } from "react";
import {
  Alert,
  Button,
  Card,
  Col,
  Empty,
  Input,
  Progress,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from "antd";
import { DownloadOutlined, ReloadOutlined } from "@ant-design/icons";
import ReactECharts from "echarts-for-react";
import { useAuth } from "../auth";
import { useI18n } from "../i18n";
import { hasPermission } from "../permissions";
import { runtimeConfig } from "../runtimeConfig";
import { displayNow, formatTimestamp } from "../utils";
import {
  capacityCSV,
  efficiency,
  loadCapacity,
  pressure,
  recommend,
  type Metric,
  type Group,
  type Report,
} from "../capacity";
import type { Dayjs } from "dayjs";

const num = (x?: number | null) => (x == null ? "—" : x.toFixed(2));
const pct = (x?: number | null) => (x == null ? "—" : (x * 100).toFixed(1) + "%");
function chart(labels: string[], lines: [string, (number | undefined)[]][], unit: string) {
  return {
    animation: false,
    color: ["#2868f0", "#0ca678", "#ed9b2c", "#8264e5"],
    tooltip: { trigger: "axis", renderMode: "richText" },
    legend: { top: 3, type: "scroll", icon: "circle", textStyle: { color: "#61728a" } },
    grid: { left: 12, right: 22, top: 43, bottom: 12, containLabel: true },
    xAxis: {
      type: "category",
      data: labels,
      boundaryGap: false,
      axisLabel: { hideOverlap: true, color: "#73849e" },
    },
    yAxis: {
      type: "value",
      min: 0,
      axisLabel: { formatter: "{value} " + unit },
      splitLine: { lineStyle: { color: "#edf1f6" } },
    },
    series: lines.map(([name, values], i) => ({
      name,
      type: "line",
      symbol: "circle",
      symbolSize: 6,
      showSymbol: labels.length < 3,
      data: values.map((x) => (x == null ? null : Number(x.toFixed(3)))),
      lineStyle: { width: 2, type: i === 2 ? "dashed" : "solid" },
      areaStyle: i === 1 ? { opacity: 0.07 } : undefined,
    })),
  };
}
export function CapacityPanel({
  namespace,
  custom,
  days,
}: {
  namespace?: string;
  custom?: [Dayjs, Dayjs];
  days: number;
}) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => (locale === "en-US" ? en : zh);
  const { session } = useAuth();
  const wf = runtimeConfig.features.workflows && hasPermission(session, "workflowsRead");
  const sql = runtimeConfig.features.sql && hasPermission(session, "sqlQuery");
  const [owner, setOwner] = useState(""),
    [image, setImage] = useState(""),
    [workflow, setWorkflow] = useState(""),
    [source, setSource] = useState("");
  const [metric, setMetric] = useState<Metric>("cpu"),
    [scope, setScope] = useState("spark");
  const [seq, reload] = useState(0);
  const [data, setData] = useState<Report>();
  const [error, setError] = useState("");
  const unit = metric === "cpu" ? "C" : "GiB";
  useEffect(() => {
    let controller: AbortController | undefined;
    setError("");
    setData(undefined);
    async function query() {
      if (document.hidden) return;
      controller?.abort();
      const current = new AbortController();
      controller = current;
      const now = displayNow(),
        [start, end] = custom ?? [now.subtract(days, "day"), now];
      const params = new URLSearchParams({
        from: start.toISOString(),
        to: end.toISOString(),
        namespace: namespace ?? "",
        owner: owner.trim(),
        image: image.trim(),
        source,
        workflow: workflow.trim(),
      });
      try {
        const report = await loadCapacity(params, current.signal);
        if (!current.signal.aborted) {
          setData(report);
          setError("");
        }
      } catch (e) {
        if (!current.signal.aborted) setError(String(e));
      }
    }
    const timer = setTimeout(query, 250),
      refresh = setInterval(query, 60000);
    document.addEventListener("visibilitychange", query);
    return () => {
      clearTimeout(timer);
      clearInterval(refresh);
      controller?.abort();
      document.removeEventListener("visibilitychange", query);
    };
  }, [owner, image, workflow, source, namespace, custom, days, seq]);
  const download = () => {
    if (!data) return;
    const a = document.createElement("a");
    a.download = "spark-capacity-" + displayNow().format("YYYYMMDD-HHmm") + ".csv";
    a.href = URL.createObjectURL(new Blob([capacityCSV(data)], { type: "text/csv;charset=utf-8" }));
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  const time = (v: { at: string }) => formatTimestamp(v.at, "MM-DD HH:mm");
  const points = data?.points ?? [];
  const pools = data?.pools ?? [];
  const series = scope === "spark" ? points : pools.filter((p) => p.pool === scope);
  const req = t("平均申请", "Mean request"),
    used = t("平均使用", "Mean usage"),
    peak = t("使用峰值", "Peak usage");
  const engines = data?.engine ?? [];
  const poolName = (s: string) =>
    s === "fixed" ? t("固定池", "Fixed pool") : t("弹性池", "Elastic pool");
  const empty = (
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={t(
        "暂无样本。请核对筛选条件，首次采集约需一分钟。",
        "No samples. Check the filters or allow a minute for initial collection.",
      )}
    />
  );
  return (
    <div className="capacity-panel">
      <div className="capacity-tools">
        <Space wrap>
          <Input
            allowClear
            value={owner}
            onChange={(e) => setOwner(e.target.value)}
            placeholder={t("按负责人筛选", "Filter owner")}
            style={{ width: 164 }}
          />
          <Input
            allowClear
            value={image}
            onChange={(e) => setImage(e.target.value)}
            placeholder={t("按镜像筛选", "Filter image")}
            style={{ width: 180 }}
          />
          {wf && (
            <Select
              style={{ width: 143 }}
              value={source}
              onChange={(v) => {
                setSource(v);
                if (v === "direct") setWorkflow("");
              }}
              options={[
                { value: "", label: t("全部来源", "All sources") },
                { value: "direct", label: t("独立作业", "Standalone") },
                { value: "workflow", label: t("工作流", "Workflows") },
              ]}
            />
          )}
          {wf && source !== "direct" && (
            <Input
              allowClear
              style={{ width: 160 }}
              value={workflow}
              onChange={(e) => setWorkflow(e.target.value)}
              placeholder={t("工作流名称", "Workflow name")}
            />
          )}
          <Button
            onClick={() => {
              setOwner("");
              setImage("");
              setWorkflow("");
              setSource("");
            }}
          >
            {t("重置", "Reset")}
          </Button>
        </Space>
        <Space>
          <Button
            aria-label={t("刷新分析", "Refresh analysis")}
            icon={<ReloadOutlined />}
            onClick={() => reload((n) => n + 1)}
          />
          <Button disabled={!data} icon={<DownloadOutlined />} onClick={download}>
            {t("导出 CSV", "Export CSV")}
          </Button>
        </Space>
      </div>
      {error && <Alert type="warning" showIcon message={error} />}
      {!data && !error && (
        <Card>
          <Spin />
        </Card>
      )}
      {data && (
        <>
          <Row gutter={[16, 16]}>
            {["fixed", "elastic"].map((pool) => {
              const rows = pools.filter((p) => p.pool === pool);
              const worst = rows
                .filter((r) => pressure(r) != null)
                .sort((a, b) => pressure(b)! - pressure(a)!)[0];
              const v = worst ? pressure(worst) : null;
              const risk = v == null ? "default" : v >= 0.9 ? "red" : v >= 0.75 ? "orange" : "green";
              return (
                <Col xs={24} lg={12} key={pool}>
                  <Card
                    size="small"
                    title={poolName(pool)}
                    extra={
                      <Tag color={risk}>
                        {v == null
                          ? t("容量未知", "Unknown capacity")
                          : v >= 0.9
                            ? t("高风险", "High risk")
                            : v >= 0.75
                              ? t("关注", "Watch")
                              : t("正常", "Normal")}
                      </Tag>
                    }
                  >
                    <div className="capacity-value">
                      <strong>{pct(v)}</strong> {t("最高分配压力", "Peak allocation pressure")}{" "}
                      {worst && time(worst)}
                    </div>
                    <Progress
                      percent={(v ?? 0) * 100}
                      showInfo={false}
                      strokeColor={
                        risk === "red" ? "#dc4754" : risk === "orange" ? "#e8a12b" : "#0ca678"
                      }
                    />
                    <Typography.Text type="secondary">
                      {worst
                        ? t("该时段最低余量", "Minimum headroom in bucket") +
                          " · " +
                          num(worst.remaining?.cpu) +
                          " C / " +
                          num(worst.remaining?.memoryGiB) +
                          " GiB"
                        : t(
                            "缺少全池采样或虚拟节点预算",
                            "Pool samples or virtual capacity budget unavailable",
                          )}
                    </Typography.Text>
                  </Card>
                </Col>
              );
            })}
          </Row>
          <Card
            title={t("容量趋势", "Capacity trends")}
            extra={
              <Segmented
                value={metric}
                onChange={(v) => setMetric(v as Metric)}
                options={[
                  { value: "cpu", label: "CPU" },
                  { value: "memoryGiB", label: t("内存", "Memory") },
                ]}
              />
            }
          >
            <div className="capacity-tools">
              <Segmented
                value={scope}
                onChange={setScope}
                options={[
                  { value: "spark", label: t("Spark 作业", "Spark jobs") },
                  ...["fixed", "elastic"].map((value) => ({ value, label: poolName(value) })),
                ]}
              />
              <Typography.Text type="secondary">
                {t("聚合间隔", "Interval")} {data.bucketMinutes} min · {t("保留", "Retention")}{" "}
                {data.retentionDays} d
              </Typography.Text>
            </div>
            {series.length ? (
              <ReactECharts
                notMerge
                style={{ height: 270 }}
                option={chart(
                  series.map(time),
                  scope === "spark"
                    ? [
                        [req, points.map((p) => p.request[metric])],
                        [used, points.map((p) => p.used?.[metric])],
                        [peak, points.map((p) => p.peak?.[metric])],
                      ]
                    : [
                        [req, series.map((p) => ("requested" in p ? p.requested[metric] : undefined))],
                        [used, series.map((p) => p.used?.[metric])],
                        [
                          t("最低余量", "Min. available"),
                          series.map((p) => ("remaining" in p ? p.remaining?.[metric] : undefined)),
                        ],
                        [
                          t("容量", "Capacity"),
                          series.map((p) => ("capacity" in p ? p.capacity?.[metric] : undefined)),
                        ],
                      ],
                  unit,
                )}
              />
            ) : (
              empty
            )}
            <Typography.Text type="secondary">
              {t(
                "作业筛选仅影响 Spark 趋势和规格分析。池压力取 CPU 与内存分配比例中的较高值，75% 关注，90% 高风险。",
                "Job filters apply to Spark trends and sizing only. Pool pressure uses the higher CPU or memory allocation ratio. Watch at 75%, high risk at 90%.",
              )}
            </Typography.Text>
          </Card>
          <Card title={t("资源效率与规格建议", "Efficiency and sizing")} extra={<Tag>{unit}</Tag>}>
            <Table<Group>
              size="small"
              scroll={{ x: 1020 }}
              rowKey={(g) => g.namespace + "/" + g.uid + g.role}
              dataSource={data.groups}
              pagination={{ pageSize: 10, showSizeChanger: false, hideOnSinglePage: true }}
              columns={[
                {
                  title: t("作业 / 负责人", "Application / owner"),
                  width: 207,
                  ellipsis: true,
                  render: (_, g) => (
                    <div title={g.application + " · " + g.uid + " · " + g.image + " · " + g.workflow}>
                      <b>{g.application}</b>
                      <small className="capacity-sub">
                        {g.namespace} · {g.owner} {g.workflow && " · " + g.workflow}
                      </small>
                    </div>
                  ),
                },
                {
                  title: t("角色", "Role"),
                  width: 107,
                  render: (_, g) => (g.role === "driver" ? "Driver" : "Executor × " + g.instances),
                },
                ...[0, 1, 2].map((i) => ({
                  title: [t("平均申请", "Avg request"), t("平均使用", "Avg used"), peak][i],
                  width: 100,
                  render: (_: unknown, g: Group) => num([g.request, g.used, g.peak][i]?.[metric]),
                })),
                {
                  title: t("利用率", "Utilization"),
                  width: 92,
                  render: (_, g) => pct(efficiency(g, metric)),
                },
                {
                  title: t("闲置率", "Idle share"),
                  width: 92,
                  sorter: (a, b) => (efficiency(b, metric) ?? 2) - (efficiency(a, metric) ?? 2),
                  render: (_, g) => {
                    const u = efficiency(g, metric);
                    return u == null ? (
                      "—"
                    ) : (
                      <Tag color={u < 0.4 ? "orange" : "blue"}>{pct(Math.max(0, 1 - u))}</Tag>
                    );
                  },
                },
                {
                  title: t("完整采样", "Coverage"),
                  width: 92,
                  render: (_, g) => g.complete + " / " + g.samples,
                },
                {
                  title: t("建议单 Pod 申请", "Target / Pod"),
                  width: 130,
                  render: (_, g) => {
                    const r = recommend(g);
                    return r ? num(r[metric]) + " " + unit : t("样本不足", "Insufficient data");
                  },
                },
              ]}
              expandable={{
                expandedRowRender: (g) => {
                  const rec = recommend(g);
                  return (
                    <Space direction="vertical">
                      <Typography.Text copyable>{g.uid}</Typography.Text>
                      <span>{g.image}</span>
                      <span>
                        {t("单 Pod 申请上限 / 实测峰值", "Max Pod request / observed peak")} · CPU{" "}
                        {num(g.podRequest.cpu)} / {num(g.podPeak?.cpu)} C · {t("内存", "Memory")}{" "}
                        {num(g.podRequest.memoryGiB)} / {num(g.podPeak?.memoryGiB)} GiB
                      </span>
                      {rec && (
                        <strong>
                          {t("建议申请", "Suggested request")} · {rec.cpu} C / {rec.memoryGiB} GiB
                        </strong>
                      )}
                      {g.role === "executor" && (
                        <span>
                          {t("实例数", "Instances")} {g.minInstances}–{g.instances} ·{" "}
                          {rec?.instances
                            ? t("保持单 Pod 规格时建议", "Alternative at current Pod size") +
                              " × " +
                              rec.instances
                            : t("保留现有伸缩策略", "Keep the existing scaling policy")}
                        </span>
                      )}
                    </Space>
                  );
                },
              }}
            />
            <Typography.Text type="secondary">
              {t(
                "按 CPU 申请核分钟列出前 200 个实例角色。至少 15 个完整分钟样本才建议调整，CPU 峰值留 25%，内存留 30%。实例数建议与规格建议分开评估。",
                "Top 200 roles by requested core-minutes. Sizing requires 15 complete minute samples, with 25% CPU and 30% memory headroom over peaks. Evaluate resizing and instance counts separately.",
              )}
            </Typography.Text>
          </Card>
          {sql && (
            <Card title={t("我的 SQL 与热引擎", "My SQL and warm engines")}>
              {data.sqlUnavailable ? (
                <Alert type="warning" message={t("查询历史暂不可用", "Query history unavailable")} />
              ) : (
                <>
                  <Table
                    size="small"
                    rowKey="tier"
                    pagination={false}
                    dataSource={data.sql ?? []}
                    columns={[
                      {
                        title: t("成功查询耗时档位", "Successful query duration"),
                        render: (_, q) =>
                          q.tier === "quick" ? "< 10 s" : q.tier === "long" ? "≥ 60 s" : "10–60 s",
                      },
                      { title: t("次数", "Runs"), dataIndex: "count" },
                      { title: t("平均排队", "Mean queue"), render: (_, q) => num(q.queue) + " s" },
                      {
                        title: t("平均执行", "Mean duration"),
                        render: (_, q) => num(q.duration) + " s",
                      },
                    ]}
                  />
                  {engines.length > 0 && (
                    <ReactECharts
                      notMerge
                      style={{ height: 220 }}
                      option={chart(
                        engines.map(time),
                        [
                          [req + " (" + unit + ")", engines.map((p) => p.request[metric])],
                          [t("查询提交", "Submissions"), engines.map((p) => p.queries)],
                          [t("活跃引擎", "Active engines"), engines.map((p) => p.engines)],
                          ["Executors", engines.map((p) => p.executors)],
                        ],
                        "",
                      )}
                    />
                  )}
                  <Typography.Text type="secondary">
                    {engines.length
                      ? t(
                          "按当前账户和时间窗关联引擎申请量，无法归因到单条 SQL。",
                          "Engine requests are correlated by account and time window, not attributed to individual queries.",
                        )
                      : t(
                          "未采到当前用户的引擎。请核对 overview.capacity.sqlEngineNamespace。",
                          "No engine samples for this account. Check overview.capacity.sqlEngineNamespace.",
                        )}
                  </Typography.Text>
                </>
              )}
            </Card>
          )}
        </>
      )}
    </div>
  );
}
