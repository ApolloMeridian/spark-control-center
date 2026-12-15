import { AutoComplete, Button, DatePicker, Input, Space } from "antd";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n";
import type { Dayjs } from "dayjs";
import type { AuditQuery } from "../auditQuery";
export function useAuditPage<T>(fetchPage: (f: AuditQuery) => Promise<{ items: T[]; total: number }>) {
  const [filters, change] = useState<AuditQuery>({ page: 1, pageSize: 20 });
  const [rows, setRows] = useState<T[]>([]);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [version, refresh] = useState(0);
  const fn = useRef(fetchPage);
  fn.current = fetchPage;
  useEffect(() => {
    let current = true;
    setLoading(true);
    setError("");
    const timer = setTimeout(() => {
      void fn
        .current(filters)
        .then((data) => {
          if (!current) return;
          if (!data.items.length && filters.page > 1) {
            change({ ...filters, page: 1 });
            return;
          }
          setRows(data.items);
          setTotal(data.total);
        })
        .catch((e) => {
          if (current) {
            setError(e.message);
            setRows([]);
            setTotal(0);
          }
        })
        .finally(() => {
          if (current) setLoading(false);
        });
    }, 220);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [filters, version]);
  const pagination = {
    total,
    current: filters.page,
    pageSize: filters.pageSize,
    showSizeChanger: true,
    showQuickJumper: true,
    onChange: (page: number, pageSize: number) => change({ ...filters, page, pageSize }),
  };
  return { filters, change, rows, pagination, error, loading, reload: () => refresh((v) => v + 1) };
}

export function AuditFilters({
  filters,
  change,
  rows,
  storage = false,
  loading,
}: {
  filters: AuditQuery;
  change: (q: AuditQuery) => void;
  rows: object[];
  storage?: boolean;
  loading: boolean;
}) {
  const { locale, t } = useI18n();
  const en = locale === "en-US";
  const [range, setRange] = useState<[Dayjs, Dayjs]>();
  const update = (fields: Partial<AuditQuery>) => change({ ...filters, ...fields, page: 1 });
  const fields = storage
    ? (["operator", "operation", "result", "tenant"] as const)
    : (["operator", "operation", "result"] as const);
  const download = () => {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(rows, null, 2)], { type: "application/json" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = "audit-page-" + filters.page + ".json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return (
    <Space wrap>
      <Input
        style={{ width: 245 }}
        allowClear
        value={filters.q ?? ""}
        placeholder={en ? "Search resource, ID or message" : "搜索资源、ID 或消息"}
        onChange={(e) => update({ q: e.target.value })}
      />
      {fields.map((field) => {
        const label = {
          operator: t("auditOperator"),
          operation: t("operation"),
          result: t("result"),
          tenant: en ? "Tenant ID" : "租户 ID",
        }[field];
        const key = storage
          ? { operator: "user", operation: "action", result: "result", tenant: "tenantId" }[field]
          : field;
        const options = [
          ...new Set(rows.map((row) => (row as Record<string, string>)[key]).filter(Boolean)),
        ].map((value) => ({ value }));
        return (
          <AutoComplete
            allowClear
            style={{ width: field === "operation" ? 210 : 145 }}
            key={field}
            aria-label={label}
            placeholder={label}
            options={options}
            value={filters[field] ?? ""}
            onChange={(value) => update({ [field]: value })}
          />
        );
      })}
      <DatePicker.RangePicker
        showTime
        value={range ?? null}
        onChange={(v) => {
          setRange(v?.[0] && v[1] ? [v[0], v[1]] : undefined);
          update({ from: v?.[0]?.toISOString(), to: v?.[1]?.toISOString() });
        }}
      />
      <Button
        onClick={() => {
          setRange(undefined);
          change({ page: 1, pageSize: filters.pageSize });
        }}
      >
        {t("resetFilters")}
      </Button>
      <Button disabled={!rows.length || loading} onClick={download}>
        {en ? "Export page · JSON" : "导出本页 · JSON"}
      </Button>
    </Space>
  );
}
