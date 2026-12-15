import { useRefresh } from "../useRefresh";
import { hasPermission } from "../permissions";
import {
  BranchesOutlined,
  DeleteOutlined,
  ExclamationCircleOutlined,
  LinkOutlined,
  RedoOutlined,
  ReloadOutlined,
  SnippetsOutlined,
  StopOutlined,
} from "@ant-design/icons";
import {
  Alert,
  Button,
  Card,
  Col,
  Descriptions,
  Row,
  Skeleton,
  Space,
  Tabs,
  Tag,
  Timeline,
  Tooltip,
  Typography,
} from "antd";
import { useCallback, useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { useAuth } from "../auth";
import { ApplicationOperationModal } from "../components/KillModal";
import { PageHeader } from "../components/PageHeader";
import { StatusTag } from "../components/StatusTag";
import { useI18n } from "../i18n";
import { sparkService } from "../service";
import { runtimeConfig } from "../runtimeConfig";
import type { SparkApplication } from "../types";
import {
  canDelete,
  canKill,
  canSubmit,
  formatCpu,
  formatDuration,
  formatMemory,
  formatTimestamp,
  isKillableState,
  isTerminalState,
} from "../utils";
import { useApplicationEvents } from "../useApplicationEvents";
import {
  ResourceSummary,
  ResourcesTab,
  ExecutorsTab,
  SchedulingTab,
  LogsTab,
  EventsTab,
  YamlTab,
} from "../components/ApplicationTabs";

export function ApplicationDetailPage() {
  const { namespace, name } = useParams();
  return <ApplicationDetail key={namespace + "/" + name} />;
}
function ApplicationDetail() {
  const { namespace = "", name = "" } = useParams();
  const navigate = useNavigate();
  const { t } = useI18n();
  const { session } = useAuth();
  const [app, setApp] = useState<SparkApplication>();
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [operation, setOperation] = useState<"kill" | "delete">();
  const [preparing, setPreparing] = useState<"clone" | "retry">();
  const [tab, setTab] = useState("resources");
  const section = ["scheduling", "events", "lifecycle"].includes(tab)
    ? "events"
    : tab === "yaml"
      ? "yaml"
      : "summary";
  const fetchDetail = useCallback(
    () => sparkService.getApplication(namespace, name, section),
    [namespace, name, section],
  );
  const load = useRefresh(
    fetchDetail,
    (value) => {
      setApp(value);
      setError("");
    },
    setError,
  );
  useEffect(() => {
    if (app && name !== app.id)
      navigate(`/applications/${encodeURIComponent(app.namespace)}/${encodeURIComponent(app.id)}`, {
        replace: true,
      });
  }, [app?.id, name, navigate]);
  useApplicationEvents(load, namespace, app?.name ?? name);
  if (error)
    return (
      <Alert
        type="error"
        showIcon
        message={error}
        action={<Button onClick={load}>{t("retry")}</Button>}
      />
    );
  if (!app) return <Skeleton active paragraph={{ rows: 10 }} />;
  const historyAvailable =
    runtimeConfig.historyServer.enabled &&
    !!runtimeConfig.historyServer.baseUrl &&
    !!app.eventLogEnabled &&
    !!app.sparkApplicationId &&
    (isTerminalState(app.state) || !!app.historical);
  const openSparkUI = () => {
    if (!app.historical && app.state === "RUNNING" && app.sparkUiAvailable) {
      navigate(
        `/applications/${encodeURIComponent(app.namespace)}/${encodeURIComponent(app.id)}/spark-ui`,
      );
      return;
    }
    if (historyAvailable) {
      window.open(
        `${runtimeConfig.historyServer.baseUrl}/${encodeURIComponent(app.sparkApplicationId!)}/jobs/`,
        "_blank",
        "noopener,noreferrer",
      );
    }
  };
  const sparkUITooltip =
    !app.historical && app.state === "RUNNING"
      ? app.sparkUiAvailable
        ? t("sparkUiLive")
        : t("sparkUiUnavailable")
      : historyAvailable
        ? t("sparkHistory")
        : t("sparkHistoryUnavailable");
  const prepare = async (mode: "clone" | "retry") => {
    setPreparing(mode);
    setActionError("");
    try {
      const result = await sparkService.prepareApplication(app.namespace, app.id, mode);
      navigate("/submit", {
        state: {
          manifest: result.serverYaml,
          namespace: result.namespace,
          source: `${app.namespace}/${app.name}`,
          mode,
        },
      });
    } catch (caught) {
      setActionError(caught instanceof Error ? caught.message : "Failed to prepare manifest");
    } finally {
      setPreparing(undefined);
    }
  };
  return (
    <>
      <PageHeader
        back={{ label: t("applications"), to: "/applications" }}
        title={
          <Space wrap>
            {app.name}
            <StatusTag state={app.state} />
            {app.historical && <Tag color="purple">{t("historicalSnapshot")}</Tag>}
          </Space>
        }
        subtitle={`${app.namespace} · ${app.cluster} · ${formatDuration(app)}`}
        extra={
          <Space wrap>
            <Button icon={<ReloadOutlined />} onClick={load}>
              {t("refresh")}
            </Button>
            {runtimeConfig.features.sparkUi && (
              <Tooltip title={sparkUITooltip}>
                <Button
                  icon={<LinkOutlined />}
                  disabled={
                    !app.historical && app.state === "RUNNING"
                      ? !app.sparkUiAvailable
                      : !historyAvailable
                  }
                  onClick={openSparkUI}
                >
                  {!app.historical && app.state === "RUNNING" ? "Spark UI" : "Spark History"}
                </Button>
              </Tooltip>
            )}
            {runtimeConfig.features.templates && hasPermission(session, "templatesWrite") && (
              <Button
                icon={<SnippetsOutlined />}
                onClick={() =>
                  void sparkService
                    .getApplication(app.namespace, app.id, "yaml")
                    .then((detail) =>
                      navigate("/templates", {
                        state: { manifest: detail.yaml, namespace: detail.namespace },
                      }),
                    )
                    .catch((e) => setActionError(e.message))
                }
              >
                {t("save")} Template
              </Button>
            )}
            {runtimeConfig.features.submit && canSubmit(session ?? "viewer") && (
              <Button
                icon={<BranchesOutlined />}
                loading={preparing === "clone"}
                onClick={() => void prepare("clone")}
              >
                {t("cloneApplication")}
              </Button>
            )}
            {runtimeConfig.features.submit &&
              canSubmit(session ?? "viewer") &&
              isTerminalState(app.state) && (
                <Button
                  icon={<RedoOutlined />}
                  loading={preparing === "retry"}
                  onClick={() => void prepare("retry")}
                >
                  {t("retryApplication")}
                </Button>
              )}
            {runtimeConfig.features.kill && isKillableState(app.state) && !app.historical && (
              <Button
                danger
                icon={<StopOutlined />}
                disabled={!canKill(session ?? "viewer")}
                onClick={() => setOperation("kill")}
              >
                {t("kill")}
              </Button>
            )}
            {runtimeConfig.features.delete && (app.historical || isTerminalState(app.state)) && (
              <Button
                danger
                icon={<DeleteOutlined />}
                disabled={
                  !canDelete(session ?? "viewer") || (app.historical && session?.role !== "admin")
                }
                onClick={() => setOperation("delete")}
              >
                {t(app.historical ? "purgeHistory" : "delete")}
              </Button>
            )}
          </Space>
        }
      />
      {actionError && (
        <Alert
          className="detail-alert"
          type="error"
          showIcon
          closable
          onClose={() => setActionError("")}
          message={actionError}
        />
      )}
      {app.errorMessage && (
        <Alert
          className="detail-alert"
          type="error"
          showIcon
          icon={<ExclamationCircleOutlined />}
          message="Application failure detected"
          description={app.errorMessage}
        />
      )}
      {!!app.diagnostics?.length && (
        <Card className="panel-card" title={t("diagnosis")}>
          <div className="diagnostic-list">
            {app.diagnostics.map((item) => (
              <div key={item.code} className={`diagnostic-card ${item.severity}`}>
                <Space>
                  <Tag color={item.severity === "error" ? "red" : "orange"}>{item.code}</Tag>
                  <Typography.Text strong>{item.summary}</Typography.Text>
                </Space>
                {item.detail && <small>{item.detail}</small>}
                {item.recommendation && (
                  <small>
                    <b>{t("recommendation")}:</b> {item.recommendation}
                  </small>
                )}
              </div>
            ))}
          </div>
        </Card>
      )}
      <Row gutter={[16, 16]} className="detail-overview">
        <Col xs={24} xl={16}>
          <Card className="panel-card">
            <Descriptions
              column={{ xs: 1, sm: 2, lg: 3 }}
              items={[
                { key: "owner", label: t("owner"), children: app.owner },
                { key: "created", label: t("createdAt"), children: formatTimestamp(app.createdAt) },
                { key: "started", label: t("startedAt"), children: formatTimestamp(app.startedAt) },
                { key: "finished", label: t("finishedAt"), children: formatTimestamp(app.finishedAt) },
                { key: "spark", label: t("sparkVersion"), children: app.sparkVersion },
                {
                  key: "submission",
                  label: t("submissionId"),
                  children: <Typography.Text copyable>{app.submissionId}</Typography.Text>,
                },
                { key: "id", label: "Spark ID", children: app.sparkApplicationId ?? "—" },
                {
                  key: "driverPod",
                  label: "Driver Pod",
                  children: <Typography.Text copyable>{app.driverPod}</Typography.Text>,
                },
                { key: "namespace", label: t("namespace"), children: app.namespace },
                {
                  key: "image",
                  label: t("image"),
                  span: 3,
                  children: <Typography.Text copyable>{app.image}</Typography.Text>,
                },
              ]}
            />
          </Card>
        </Col>
        <Col xs={24} xl={8}>
          <Card className="panel-card mini-resources">
            <div>
              <span>Driver</span>
              <b>
                {formatCpu(app.driver.request.cpu)} · {formatMemory(app.driver.request.memoryGiB)}
              </b>
            </div>
            <div>
              <span>Executors</span>
              <b>{app.executors.length} pods</b>
            </div>
            <div>
              <span>Node pools</span>
              <b>{new Set(app.executors.map((e) => e.nodePool).filter(Boolean)).size} pools</b>
            </div>
          </Card>
        </Col>
      </Row>
      <Tabs
        className="detail-tabs"
        activeKey={tab}
        onChange={setTab}
        destroyOnHidden
        items={[
          { key: "resources", label: t("resources"), children: <ResourcesTab app={app} /> },
          {
            key: "executors",
            label: `${t("executors")} (${app.executors.length})`,
            children: <ExecutorsTab app={app} />,
          },
          { key: "scheduling", label: t("scheduling"), children: <SchedulingTab app={app} /> },
          { key: "logs", label: t("logs"), children: <LogsTab app={app} /> },
          {
            key: "lifecycle",
            label: `${t("lifecycle")} (${app.lifecycle?.length ?? 0})`,
            children: (
              <Card className="panel-card">
                <Timeline
                  items={(app.lifecycle ?? []).map((item) => ({
                    color: item.type === "warning" ? "red" : item.type === "finished" ? "green" : "blue",
                    children: (
                      <div>
                        <Typography.Text strong>{item.title}</Typography.Text>
                        <Typography.Text type="secondary">
                          {" "}
                          · {formatTimestamp(item.time)}
                        </Typography.Text>
                        {item.detail && (
                          <Typography.Paragraph type="secondary">{item.detail}</Typography.Paragraph>
                        )}
                      </div>
                    ),
                  }))}
                />
              </Card>
            ),
          },
          {
            key: "events",
            label: `${t("events")} (${app.events.length})`,
            children: <EventsTab app={app} />,
          },
          { key: "yaml", label: t("yaml"), children: <YamlTab app={app} /> },
        ]}
      />
      {operation && (
        <ApplicationOperationModal
          application={app}
          operation={operation}
          open
          onClose={() => setOperation(undefined)}
          onCompleted={() => {
            if (operation === "delete") navigate("/applications");
            else void load();
          }}
        />
      )}
    </>
  );
}
