import { Alert, Button, Typography, Table, Tag } from "antd";
import { useAuth } from "../auth";
import { storageService } from "../objectStorage";
import { useI18n } from "../i18n";
import { formatTimestamp } from "../utils";
import { AuditFilters, useAuditPage } from "./AuditFilters";
export function StorageAudit() {
  const { session } = useAuth();
  const audit = useAuditPage(storageService(session).auditPage);
  const { locale } = useI18n();
  const text = (zh: string, en: string) => (locale === "en-US" ? en : zh);
  return (
    <>
      {" "}
      <Typography.Paragraph type="secondary">
        {text(
          "记录上传、下载、新建、编辑、删除、复制和权限变更；不记录目录浏览或分片。",
          "Records uploads, downloads, creates, edits, deletes, copies and policy changes; not browsing or individual parts.",
        )}
      </Typography.Paragraph>
      <AuditFilters {...audit} storage />
      {audit.error && <Alert type="error" message={audit.error} />}
      <Button onClick={() => audit.reload()}>{text("刷新", "Refresh")}</Button>
      <Table
        rowKey="id"
        size="small"
        dataSource={audit.rows}
        loading={audit.loading}
        pagination={audit.pagination}
        scroll={{ x: 1040 }}
        columns={[
          {
            title: text("时间", "Time"),
            dataIndex: "created",
            width: 200,
            render: (v: string) => formatTimestamp(v),
          },
          {
            title: text("操作人", "User"),
            dataIndex: "user",
            width: 140,
          },
          {
            title: text("租户 ID", "Tenant ID"),
            dataIndex: "tenantId",
            width: 140,
            render: (v?: string) => v || "—",
          },
          {
            title: text("操作", "Action"),
            dataIndex: "action",
            width: 140,
          },
          {
            title: text("对象", "Object"),
            dataIndex: "key",
            render: (_, r) => [r.connection, r.bucket, r.key].join("/"),
            ellipsis: true,
          },
          {
            title: text("结果", "Result"),
            dataIndex: "result",
            width: 120,
            render: (v: string) => (
              <Tag color={v === "succeeded" ? "green" : v === "pending" ? "blue" : "orange"}>{v}</Tag>
            ),
          },
        ]}
      />
    </>
  );
}
