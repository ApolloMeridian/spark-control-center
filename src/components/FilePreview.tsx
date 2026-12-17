import {
  Alert,
  Button,
  Input,
  Select,
  Space,
  Spin,
  Tag,
  Typography,
} from "antd";
import { SearchOutlined } from "@ant-design/icons";
import { useEffect, useRef, useState } from "react";
import type {
  DataPreview,
  PreviewSearch,
  StorageTarget,
} from "../objectStorage";
import { ResultGrid } from "./ResultGrid";

type Props = {
  en: boolean;
  target: StorageTarget;
  load: (
    target: StorageTarget,
    search?: PreviewSearch,
    signal?: AbortSignal,
  ) => Promise<DataPreview>;
  report: (error: unknown) => string;
};

export function FilePreview({ en, target, load, report }: Props) {
  const [sample, setSample] = useState<DataPreview>();
  const [result, setResult] = useState<DataPreview>();
  const [input, setInput] = useState("");
  const [column, setColumn] = useState(-1);
  const [exact, setExact] = useState(true);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Error>();
  const [retry, setRetry] = useState(0);
  const pending = useRef<AbortController>();
  const t = (zh: string, english: string) => (en ? english : zh);

  useEffect(() => {
    const ctrl = new AbortController();
    setFailure(undefined);
    load(target, undefined, ctrl.signal)
      .then((data) => {
        if (!ctrl.signal.aborted) setSample(data);
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setFailure(err);
      });
    return () => {
      ctrl.abort();
      pending.current?.abort();
    };
  }, [load, target, retry]);

  const keys = [
    ...new Set(
      input
        .split(/\r?\n/)
        .map((k) => k.trim())
        .filter(Boolean),
    ),
  ];
  const invalid =
    keys.length > 20 || keys.some((k) => Array.from(k).length > 256);

  function clearResults() {
    pending.current?.abort();
    pending.current = undefined;
    setFailure(undefined);
    setBusy(false);
    setResult(undefined);
  }

  async function search() {
    if (!sample || pending.current || !keys.length || invalid) return;
    const ctrl = new AbortController();
    pending.current = ctrl;
    setBusy(true);
    setFailure(undefined);
    setResult(undefined);
    try {
      const response = await load(
        target,
        {
          keys,
          version: sample.version,
          exact,
          column: column < 0 ? undefined : column,
        },
        ctrl.signal,
      );
      if (ctrl.signal.aborted) return;
      if (
        !response.complete ||
        response.counts?.length !== keys.length ||
        response.version !== sample.version ||
        response.hits?.length !== response.rows.length
      )
        throw new Error("preview_decode_failed");
      setResult(response);
    } catch (e) {
      if (!ctrl.signal.aborted) setFailure(e as Error);
    } finally {
      if (pending.current === ctrl) {
        setBusy(false);
        pending.current = undefined;
      }
    }
  }

  if (!sample)
    return failure ? (
      <Alert
        type="error"
        showIcon
        message={report(failure)}
        action={
          <Button onClick={() => setRetry((n) => n + 1)}>
            {t("重试", "Retry")}
          </Button>
        }
      />
    ) : (
      <Spin />
    );

  return (
    <Space
      direction="vertical"
      size={14}
      style={{ width: "100%", minWidth: 0 }}
    >
      <Space wrap>
        <Select
          aria-label={t("搜索列", "Search column")}
          style={{ width: 210 }}
          showSearch
          optionFilterProp="label"
          value={column}
          disabled={busy}
          onChange={(v) => {
            clearResults();
            setColumn(v);
          }}
          options={[
            { value: -1, label: t("所有列", "All columns") },
            ...sample.columns.map((label, value) => ({ label, value })),
          ]}
        />
        <Select
          aria-label={t("匹配方式", "Match mode")}
          style={{ width: 225 }}
          value={exact ? "exact" : "contains"}
          onChange={(v) => {
            clearResults();
            setExact(v === "exact");
          }}
          disabled={busy}
          options={[
            {
              value: "contains",
              label: t("包含（忽略大小写）", "Contains (ignore case)"),
            },
            {
              value: "exact",
              label: t("精确匹配（区分大小写）", "Exact (case-sensitive)"),
            },
          ]}
        />
      </Space>
      <Input.TextArea
        value={input}
        readOnly={busy}
        allowClear={!busy}
        autoSize={{ minRows: 2, maxRows: 5 }}
        aria-label={t("搜索值", "Search values")}
        placeholder={t(
          "每行一个值，匹配任意一个，最多 20 个。Ctrl + Enter 搜索",
          "One value per line, match any of up to 20. Ctrl + Enter to search",
        )}
        onChange={(e) => {
          clearResults();
          setInput(e.target.value);
        }}
        onPressEnter={(e) => {
          if ((e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
            e.preventDefault();
            void search();
          }
        }}
      />
      <Space wrap>
        <Button
          type="primary"
          icon={<SearchOutlined aria-hidden />}
          loading={busy}
          disabled={!keys.length || invalid || !!result}
          onClick={() => void search()}
        >
          {busy
            ? t("扫描中", "Scanning")
            : t("搜索整个文件", "Search entire file")}
        </Button>
        {busy ? (
          <Button onClick={clearResults}>{t("取消扫描", "Cancel scan")}</Button>
        ) : (
          <Button
            onClick={() => {
              clearResults();
              setInput("");
              setColumn(-1);
              setExact(true);
            }}
          >
            {t("重置", "Reset")}
          </Button>
        )}
        {invalid ? (
          <Typography.Text type="danger">
            {t(
              "最多 20 个值，每个不超过 256 字符",
              "Up to 20 values, 256 characters each",
            )}
          </Typography.Text>
        ) : (
          keys.length > 0 && (
            <Typography.Text type="secondary">
              {t("搜索值", "Values")} · {keys.length} / 20
            </Typography.Text>
          )
        )}
      </Space>
      {failure && (
        <Alert
          type="warning"
          showIcon
          message={t(
            "扫描未完成，无法确认是否存在",
            "Scan incomplete. Matches could not be verified.",
          )}
          description={report(failure)}
        />
      )}
      {result ? (
        <>
          <Typography.Text strong>
            {en
              ? `Scanned ${result.scanned.toLocaleString()} rows · ${result.matched.toLocaleString()} matched · ${result.rows.length} shown`
              : `已扫描全部 ${result.scanned.toLocaleString()} 行 · 命中 ${result.matched.toLocaleString()} 行 · 展示 ${result.rows.length} 行`}
          </Typography.Text>
          <div
            style={{ display: "flex", gap: 6, flexWrap: "wrap", marginTop: 8 }}
          >
            {keys.map((key, i) => (
              <Tag
                key={key}
                color={result.counts[i] ? "green" : "default"}
                title={key}
              >
                <span
                  style={{
                    display: "inline-block",
                    verticalAlign: "bottom",
                    whiteSpace: "nowrap",
                    maxWidth: 230,
                    overflow: "hidden",
                    textOverflow: "ellipsis",
                  }}
                >
                  {key}
                </span>
                {" · "}
                {result.counts[i].toLocaleString()}{" "}
                {t("行", result.counts[i] === 1 ? "row" : "rows")}
              </Tag>
            ))}
          </div>
          {result.matched === 0 ? (
            <Alert
              type="info"
              showIcon
              message={t(
                "整个文件中没有匹配的值",
                "No matching values in this file",
              )}
            />
          ) : (
            <ResultGrid
              en={en}
              externalFilter
              key="matches"
              columns={[
                t("原始行号", "File row"),
                t("首个命中列", "First matched column"),
                ...result.columns,
              ]}
              rows={result.rows.map((row, i) => [
                result.hits[i].row,
                result.hits[i].column,
                ...row,
              ])}
            />
          )}
        </>
      ) : (
        !busy && (
          <>
            <Typography.Text type="secondary">
              {t(
                "文件预览 · 最多 50 行、64 列。搜索会检查完整值。",
                "Preview · up to 50 rows and 64 columns. Search checks full values.",
              )}
            </Typography.Text>
            <ResultGrid en={en} externalFilter key="preview" {...sample} />
          </>
        )
      )}
    </Space>
  );
}
