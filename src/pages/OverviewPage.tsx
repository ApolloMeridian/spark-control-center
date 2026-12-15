import { CapacityPanel } from "../components/CapacityPanel";
import { Segmented } from "antd";
import { overviewLink } from "../overviewFilters";
import { useRefresh } from "../useRefresh";
import {
  ArrowRightOutlined,
  ClockCircleOutlined,
  ExclamationCircleOutlined,
  HistoryOutlined,
} from "@ant-design/icons";
import {
  Alert,
  Button,
  Card,
  Col,
  DatePicker,
  Progress,
  Row,
  Select,
  Skeleton,
  Space,
  Statistic,
  Table,
} from "antd";
import ReactECharts from "echarts-for-react";
import type { Dayjs } from "dayjs";
import { useCallback, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useI18n } from "../i18n";
import { sparkService } from "../service";
import type { DashboardSummary, SparkApplication } from "../types";
import { displayNow, formatTimestamp, stateColor } from "../utils";
import { PoolCards } from "../components/PoolCards";
import { PageHeader } from "../components/PageHeader";
import { StatusTag } from "../components/StatusTag";
import { runtimeConfig } from "../runtimeConfig";
import { useApplicationEvents } from "../useApplicationEvents";

import { useNamespace } from "../useNamespace";
export function OverviewPage() {
  const { namespace: scopeNamespace } = useNamespace();
  const { t, locale } = useI18n();
  const [view, setView] = useState("live");
  const navigate = useNavigate();
  const [summary, setSummary] = useState<DashboardSummary>();
  const [apps, setApps] = useState<SparkApplication[]>([]);
  const [error, setError] = useState("");
  const [lastUpdated, setLastUpdated] = useState<Dayjs>();
  const [custom, setCustom] = useState<[Dayjs, Dayjs]>();
  const [days, setDays] = useState(runtimeConfig.dashboard.defaultHistoryDays);
  const now = lastUpdated ?? displayNow();
  const historyRange: [Dayjs, Dayjs] = custom ?? [now.subtract(days, "day"), now];
  const fetchSummary = useCallback(async () => {
    const end = displayNow();
    const [from, to] = custom ?? [end.subtract(days, "day"), end];
    return sparkService.getSummary({
      namespace: scopeNamespace,
      from: from.toISOString(),
      to: to.toISOString(),
    });
  }, [custom, days, scopeNamespace]);
  const load = useRefresh(
    fetchSummary,
    (s) => {
      setError("");
      setSummary(s);
      setApps(s.applications ?? []);
      setLastUpdated(displayNow());
    },
    setError,
  );
  useApplicationEvents(load, scopeNamespace);
  if (error && view === "live")
    return (
      <Alert
        type="error"
        showIcon
        message={error}
        action={<Button onClick={load}>{t("retry")}</Button>}
      />
    );
  const failures = apps.filter((app) => ["FAILED", "SUBMISSION_FAILED"].includes(app.state)).slice(0, 4);
  const statusData = Object.entries(summary?.byState ?? {})
    .filter(([, value]) => value > 0)
    .map(([state, value]) => ({
      name: state,
      value,
      itemStyle: { color: stateColor[state as keyof typeof stateColor] },
    }));
  const chartOption = {
    animation: false,
    tooltip: { trigger: "item" },
    legend: { type: "scroll", bottom: 0, icon: "circle", itemWidth: 8, textStyle: { color: "#647087" } },
    series: [
      {
        type: "pie",
        radius: ["58%", "78%"],
        center: ["50%", "43%"],
        label: { show: false },
        data: statusData,
      },
    ],
  };
  return (
    <>
      <PageHeader
        title={t("overview")}
        subtitle={`${runtimeConfig.cluster.name} · ${lastUpdated ? formatTimestamp(lastUpdated, "HH:mm:ss") : "—"}`}
        extra={
          <Space wrap>
            <DatePicker.RangePicker
              aria-label={t("historyRange")}
              allowClear={false}
              value={historyRange}
              showTime
              format="YYYY-MM-DD HH:mm"
              onChange={(value) => {
                if (value?.[0] && value[1]) setCustom([value[0], value[1]]);
              }}
            />
            <Select
              value={custom ? undefined : days}
              placeholder={t("historyRange")}
              options={[...new Set([1, 7, 30, 90, runtimeConfig.dashboard.defaultHistoryDays])].map(
                (value) => ({ value, label: value === 1 ? "24h" : value + "d" }),
              )}
              onChange={(n) => {
                setDays(n);
                setCustom(undefined);
              }}
            />
            {view === "live" && <Button onClick={load}>{t("refresh")}</Button>}
          </Space>
        }
      />
      <Segmented
        style={{ marginBottom: 16 }}
        options={[
          { value: "live", label: locale === "en-US" ? "Live overview" : "实时总览" },
          { value: "capacity", label: locale === "en-US" ? "Capacity & efficiency" : "容量与效率" },
        ]}
        value={view}
        onChange={setView}
      />
      {view === "capacity" ? (
        <CapacityPanel namespace={scopeNamespace} custom={custom} days={days} />
      ) : !summary ? (
        <Skeleton active />
      ) : (
        <>
          <Row gutter={[16, 16]} className="status-grid">
            {[
              ["RUNNING", t("running"), summary.byState.RUNNING ?? 0, "#12a878"],
              [
                "PENDING",
                t("pending"),
                (summary.byState.PENDING ?? 0) + (summary.byState.SUBMITTED ?? 0),
                "#e5a11a",
              ],
              [
                "FAILED",
                t("failed"),
                (summary.byState.FAILED ?? 0) + (summary.byState.SUBMISSION_FAILED ?? 0),
                "#e44c55",
              ],
              ["COMPLETED", t("completed"), summary.byState.COMPLETED ?? 0, "#2878ff"],
              ["HISTORY", t("historicalSubmitted"), summary.history.submitted, "#7a58e8"],
              ["HISTORY_FAILED", t("historicalFailed"), summary.history.failed, "#c9323d"],
            ].map(([key, label, value, color]) => (
              <Col xs={12} lg={8} xl={4} key={key as string}>
                <Card
                  className="stat-card"
                  onClick={() => navigate(overviewLink(String(key), scopeNamespace, summary.history))}
                >
                  <div className="stat-accent" style={{ background: color as string }} />
                  <Statistic
                    title={
                      <Space size={6}>
                        {String(key).startsWith("HISTORY") && <HistoryOutlined />}
                        {label}
                      </Space>
                    }
                    value={value as number}
                    suffix={!String(key).startsWith("HISTORY") ? <ArrowRightOutlined /> : undefined}
                  />
                </Card>
              </Col>
            ))}
          </Row>
          <Row gutter={[16, 16]} className="dashboard-row">
            <Col xs={24} xl={16}>
              {summary.resourcePools ? (
                <>
                  <PoolCards
                    title={t("fixedResourcePool")}
                    usage={summary.resourcePools.fixed}
                    capacity={summary.capacity}
                  />
                  <PoolCards title={t("elasticResourcePool")} usage={summary.resourcePools.elastic} />
                </>
              ) : (
                <PoolCards
                  title={t("applicationResources")}
                  usage={summary}
                  capacity={
                    summary.capacity.cpu > 0 || summary.capacity.memoryGiB > 0
                      ? summary.capacity
                      : undefined
                  }
                />
              )}
              <Card
                className="panel-card"
                title={
                  <Space>
                    <ExclamationCircleOutlined className="danger-text" />
                    {t("recentFailures")}
                  </Space>
                }
                extra={
                  <Button
                    type="link"
                    onClick={() =>
                      navigate(overviewLink("FAILED,SUBMISSION_FAILED,FAILING", scopeNamespace))
                    }
                  >
                    {t("applications")} <ArrowRightOutlined />
                  </Button>
                }
              >
                <Table
                  size="small"
                  pagination={false}
                  rowKey="id"
                  dataSource={failures}
                  onRow={(record) => ({
                    onClick: () => navigate(`/applications/${record.namespace}/${record.id}`),
                  })}
                  columns={[
                    {
                      title: t("application"),
                      dataIndex: "name",
                      render: (value, row) => (
                        <div>
                          <b>{value}</b>
                          <small className="cell-subtitle">{row.namespace}</small>
                        </div>
                      ),
                    },
                    {
                      title: t("status"),
                      dataIndex: "state",
                      render: (state) => <StatusTag state={state} />,
                    },
                    { title: t("owner"), dataIndex: "owner" },
                    { title: t("failureReason"), dataIndex: "errorMessage", ellipsis: true },
                  ]}
                />
              </Card>
            </Col>
            <Col xs={24} xl={8}>
              <Card className="panel-card health-card" title={t("applicationHealth")}>
                <ReactECharts option={chartOption} style={{ height: 245 }} />
                <div className="donut-center">
                  <b>{summary.total}</b>
                  <span>{t("totalApplications")}</span>
                </div>
              </Card>
              <Card className="panel-card scheduling-card" title={t("scheduling")}>
                <div className="pool-row">
                  <span>
                    <i className="pool-dot baseline" />
                    {t("baselinePool")}
                  </span>
                  <b>{summary.nodePools.baseline}</b>
                </div>
                <Progress
                  percent={Math.round(
                    (summary.nodePools.baseline /
                      Math.max(1, summary.nodePools.baseline + summary.nodePools.autoscale)) *
                      100,
                  )}
                  showInfo={false}
                  strokeColor="#2868f0"
                />
                <div className="pool-row">
                  <span>
                    <i className="pool-dot autoscale" />
                    {t("autoscalePool")}
                  </span>
                  <b>{summary.nodePools.autoscale}</b>
                </div>
                <Progress
                  percent={Math.round(
                    (summary.nodePools.autoscale /
                      Math.max(1, summary.nodePools.baseline + summary.nodePools.autoscale)) *
                      100,
                  )}
                  showInfo={false}
                  strokeColor="#12a878"
                />
                {summary.nodePools.pending > 0 && (
                  <div className="pending-callout">
                    <ClockCircleOutlined />
                    <span>
                      <b>
                        {summary.nodePools.pending} {t("podsPending")}
                      </b>
                      <small>{t("waitingCapacity")}</small>
                    </span>
                  </div>
                )}
              </Card>
            </Col>
          </Row>
        </>
      )}
    </>
  );
}
