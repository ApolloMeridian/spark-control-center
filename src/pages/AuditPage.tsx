import { ReloadOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Table, Tag, Typography } from "antd";
import { AuditFilters, useAuditPage } from "../components/AuditFilters";
import type { ColumnsType } from "antd/es/table";

import { Navigate } from "react-router-dom";
import { useAuth } from "../auth";
import { PageHeader } from "../components/PageHeader";
import { useI18n } from "../i18n";
import { operationsService } from "../service";
import { runtimeConfig } from "../runtimeConfig";
import type { OperationAudit } from "../types";
import { formatTimestamp } from "../utils";
import { operationColor } from "../audit";

export function AuditPage() {
  const { session } = useAuth();
  const { t, locale } = useI18n();
  const en = locale === "en-US";
  const audit = useAuditPage(operationsService.auditPage);
  const { rows, error, loading, reload: load } = audit;
  if (!runtimeConfig.features.audit || session?.role !== "admin")
    return <Navigate to="/overview" replace />;
  const columns: ColumnsType<OperationAudit> = [
    {
      title: t("timestamp"),
      dataIndex: "timestamp",
      width: 185,
      render: (v) => formatTimestamp(v),
    },
    {
      title: en ? "Resource" : "资源",
      dataIndex: "applicationName",
      width: 240,
      ellipsis: true,
      render: (v, row) => (
        <div title={v}>
          <b>{v}</b>
          <small className="cell-subtitle">{row.namespace}</small>
        </div>
      ),
    },
    {
      title: t("auditOperator"),
      dataIndex: "operator",
      width: 150,
      ellipsis: true,
    },
    {
      title: t("operation"),
      dataIndex: "operation",
      width: 260,
      render: (v) => (
        <Tag className="audit-operation-tag" color={operationColor(v)} title={v}>
          {v}
        </Tag>
      ),
    },
    {
      title: t("result"),
      dataIndex: "result",
      width: 120,
      render: (v) => (
        <Tag color={v === "SUCCESS" ? "success" : v === "FAILED" ? "error" : "default"}>{v}</Tag>
      ),
    },
    {
      title: t("reason"),
      dataIndex: "reason",
      width: 220,
      ellipsis: true,
      render: (v) => v || "—",
    },
    {
      title: t("message"),
      dataIndex: "message",
      width: 320,
      render: (value: string) => (
        <Typography.Paragraph
          style={{ margin: 0 }}
          ellipsis={{ rows: 3, expandable: true, tooltip: value }}
        >
          {value}
        </Typography.Paragraph>
      ),
    },
  ];
  return (
    <>
      <PageHeader
        title={t("audit")}
        subtitle={
          en
            ? "Configuration changes, workflow activity and operator actions"
            : "配置变更、工作流执行与操作历史"
        }
        extra={
          <Button icon={<ReloadOutlined />} onClick={load}>
            {t("refresh")}
          </Button>
        }
      />
      <Card className="filter-card">
        <AuditFilters {...audit} />
      </Card>
      {error && (
        <Alert
          type="error"
          showIcon
          message={error}
          action={<Button onClick={load}>{t("retry")}</Button>}
          style={{ marginBottom: 14 }}
        />
      )}
      <Card className="table-card">
        <Table
          rowKey="id"
          loading={loading}
          dataSource={rows}
          expandable={{
            expandedRowRender: (row) => (
              <pre style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
                {JSON.stringify(
                  {
                    id: row.id,
                    tenantId: row.tenantId,
                    sqlDetails: row.sqlDetails,
                    reason: row.reason,
                    message: row.message,
                  },
                  null,
                  2,
                )}
              </pre>
            ),
          }}
          columns={columns}
          tableLayout="fixed"
          scroll={{ x: 1495 }}
          pagination={{
            ...audit.pagination,
            showTotal: (total) => total + (en ? " records" : " 条记录"),
          }}
          locale={{
            emptyText: (
              <div className="audit-empty">
                <Typography.Title level={4}>
                  {en ? "No matching audit records" : "暂无匹配的审计记录"}
                </Typography.Title>
                <Typography.Text type="secondary">
                  {en
                    ? "Try adjusting your filters, or perform an administrator action."
                    : "请调整筛选条件，或执行管理员操作。"}
                </Typography.Text>
              </div>
            ),
          }}
        />
      </Card>
    </>
  );
}
