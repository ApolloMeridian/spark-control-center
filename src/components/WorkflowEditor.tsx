import { DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import {
  Alert,
  Button,
  Card,
  Col,
  Form,
  Input,
  InputNumber,
  Select,
  Row,
  Space,
  Switch,
  Tabs,
  Tag,
  Typography,
} from "antd";
import { sqlRequest } from "./SqlCatalog";
import { useAuth } from "../auth";
import { runtimeConfig } from "../runtimeConfig";
import { hasPermission } from "../permissions";
import { useState } from "react";
import { WorkflowGraph } from "./WorkflowGraph";
export { WorkflowGraph } from "./WorkflowGraph";
import { TemplateParametersEditor } from "./TemplateParametersEditor";
import type { ApplicationTemplate } from "../types";
import {
  newNode,
  validateDAG,
  type Workflow,
  type WorkflowNode,
} from "../workflows";

export function strategyOptions(en: boolean) {
  return [
    { value: "parallel", label: en ? "Parallel" : "并行" },
    { value: "serial_wait", label: en ? "Serial wait" : "串行等待" },
    { value: "serial_discard", label: en ? "Serial discard" : "串行抛弃" },
  ];
}

export function WorkflowEditor({
  value,
  onChange,
  templates,
  namespaces,
  en,
}: {
  value: Workflow;
  onChange: (value: Workflow) => void;
  templates: ApplicationTemplate[];
  namespaces: string[];
  en: boolean;
}) {
  const { session } = useAuth();
  const canSQL =
    runtimeConfig.features.sql && hasPermission(session, "sqlQuery");
  const [scripts, setScripts] = useState<
    { id: string; name: string; sql: string; version: number }[]
  >([]);
  const [unavailable, setUnavailable] = useState(false);
  const [selected, setSelected] = useState(value.nodes[0]?.id);
  const node = value.nodes.find((n) => n.id === selected);
  const updateNode = (change: Partial<WorkflowNode>) =>
    onChange({
      ...value,
      nodes: value.nodes.map((n) =>
        n.id === selected ? { ...n, ...change } : n,
      ),
    });
  const update = (change: Partial<Workflow>) =>
    onChange({ ...value, ...change });
  const error = validateDAG(value.nodes);
  const chooseNode = (key: string) => {
    setSelected(key);
  };
  return (
    <Form layout="vertical">
      <Row gutter={16}>
        <Col xs={24} md={9}>
          <Form.Item label={en ? "Workflow name" : "工作流名称"} required>
            <Input
              value={value.name}
              maxLength={100}
              onChange={(e) => update({ name: e.target.value })}
            />
          </Form.Item>
        </Col>
        <Col xs={12} md={5}>
          <Form.Item label={en ? "Concurrency strategy" : "并发策略"}>
            <Select
              value={value.strategy}
              options={strategyOptions(en)}
              onChange={(strategy) => update({ strategy })}
            />
          </Form.Item>
        </Col>
        <Col xs={12} md={5}>
          <Form.Item label={en ? "Time zone" : "时区"}>
            <Input
              value={value.timeZone}
              onChange={(e) => update({ timeZone: e.target.value })}
            />
          </Form.Item>
        </Col>
        <Col xs={12} md={5}>
          <Form.Item label={en ? "Enabled" : "启用"}>
            <Switch
              checked={value.enabled}
              onChange={(enabled) => update({ enabled })}
            />
          </Form.Item>
        </Col>
      </Row>
      <Row gutter={16}>
        <Col xs={24} md={14}>
          <Form.Item label={en ? "Description" : "描述"}>
            <Input
              value={value.description}
              onChange={(e) => update({ description: e.target.value })}
            />
          </Form.Item>
        </Col>
        <Col xs={12} md={5}>
          <Form.Item label={en ? "Parallel tasks" : "并行任务上限"}>
            <InputNumber
              min={1}
              max={100}
              value={value.maxParallel}
              onChange={(v) => update({ maxParallel: v || 1 })}
            />
          </Form.Item>
        </Col>
        <Col xs={12} md={5}>
          <Form.Item
            label={en ? "Timeout (minutes, 0 = off)" : "超时（分钟，0 为关闭）"}
          >
            <InputNumber
              min={0}
              value={value.timeoutMinutes}
              onChange={(v) => update({ timeoutMinutes: v || 0 })}
            />
          </Form.Item>
        </Col>
      </Row>
      {error && (
        <Alert
          type="error"
          message={
            en ? error : "存在循环依赖、缺失任务或重复 ID，请检查依赖配置。"
          }
          showIcon
          style={{ marginBottom: 12 }}
        />
      )}
      <Card
        size="small"
        title={en ? "Task dependencies" : "任务依赖图"}
        extra={
          <Button
            size="small"
            icon={<PlusOutlined />}
            onClick={() => {
              const n = newNode(namespaces[0] || "", value.nodes.length);
              update({ nodes: [...value.nodes, n] });
              chooseNode(n.id);
            }}
          >
            {en ? "Add task" : "添加任务"}
          </Button>
        }
      >
        <WorkflowGraph
          nodes={value.nodes}
          onChange={(nodes) => update({ nodes })}
          selected={selected}
          onSelect={chooseNode}
          en={en}
        />
        <Select
          style={{ width: "100%", marginTop: 10 }}
          value={selected}
          options={value.nodes.map((n) => ({ value: n.id, label: n.name }))}
          onChange={chooseNode}
          aria-label={en ? "Select task" : "选择任务"}
        />
      </Card>
      {node && (
        <Card
          size="small"
          style={{ marginTop: 14 }}
          title={
            <Space>
              {en ? "Task configuration" : "任务配置"}
              <Tag>{node.id}</Tag>
            </Space>
          }
          extra={
            <Button
              danger
              size="small"
              disabled={value.nodes.length === 1}
              icon={<DeleteOutlined />}
              onClick={() => {
                const nodes = value.nodes
                  .filter((n) => n.id !== node.id)
                  .map((n) => ({
                    ...n,
                    dependsOn: n.dependsOn.filter((d) => d !== node.id),
                  }));
                update({ nodes });
                chooseNode(nodes[0].id);
              }}
            >
              {en ? "Remove task" : "移除任务"}
            </Button>
          }
        >
          <Row gutter={16}>
            <Col xs={24} md={8}>
              <Form.Item label={en ? "Task name" : "任务名称"} required>
                <Input
                  value={node.name}
                  onChange={(e) => updateNode({ name: e.target.value })}
                />
              </Form.Item>
            </Col>
            <Col xs={12} md={8}>
              <Form.Item label={en ? "Namespace" : "命名空间"} required>
                <Select
                  value={node.namespace}
                  options={namespaces.map((ns) => ({ value: ns, label: ns }))}
                  onChange={(namespace) =>
                    updateNode({
                      namespace,
                      templateId: "",
                      templateVersion: undefined,
                    })
                  }
                />
              </Form.Item>
            </Col>
            <Col xs={12} md={8}>
              <Form.Item
                label={en ? "Across-instance strategy" : "跨实例并发策略"}
              >
                <Select
                  value={node.strategy}
                  options={strategyOptions(en)}
                  onChange={(strategy) => updateNode({ strategy })}
                />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item label={en ? "Wait for tasks" : "等待上游任务"}>
            <Select
              mode="multiple"
              value={node.dependsOn}
              options={value.nodes
                .filter((n) => n.id !== node.id)
                .map((n) => ({ value: n.id, label: n.name }))}
              onChange={(dependsOn) => updateNode({ dependsOn })}
            />
          </Form.Item>
          <Row gutter={16}>
            {node.kind !== "sql" && (
              <Col xs={12} md={8}>
                <Form.Item
                  label={
                    en ? "Unique application name suffix" : "作业名称唯一后缀"
                  }
                  extra={
                    en
                      ? "Time + instance ID + attempt. Off: CREATE conflicts fail, never overwrite."
                      : "时间 + 实例标识 + 尝试号。关闭时，同名 CREATE 冲突将失败，不会覆盖。"
                  }
                >
                  <Switch
                    checked={node.nameSuffix !== false}
                    onChange={(nameSuffix) => updateNode({ nameSuffix })}
                  />
                </Form.Item>
              </Col>
            )}
            <Col xs={12} md={8}>
              <Form.Item label={en ? "Retries" : "重试次数"}>
                <InputNumber
                  min={0}
                  max={10}
                  value={node.retries}
                  onChange={(v) => updateNode({ retries: v || 0 })}
                />
              </Form.Item>
            </Col>
            <Col xs={12} md={8}>
              <Form.Item
                label={en ? "Task timeout (minutes)" : "任务超时（分钟）"}
              >
                <InputNumber
                  min={0}
                  value={node.timeoutMinutes}
                  onChange={(v) => updateNode({ timeoutMinutes: v || 0 })}
                />
              </Form.Item>
            </Col>
          </Row>
          {(canSQL || node.kind === "sql") && (
            <Form.Item label={en ? "Task type" : "任务类型"}>
              <Select
                disabled={!canSQL}
                value={node.kind || "spark"}
                options={[
                  { value: "spark", label: "SparkApplication" },
                  { value: "sql", label: "Spark SQL" },
                ]}
                onChange={(kind) =>
                  updateNode({
                    kind,
                    templateId: "",
                    templateVersion: undefined,
                    manifest:
                      kind === "sql"
                        ? "SELECT 1"
                        : newNode(node.namespace, 0).manifest,
                    values: {},
                    parameters: [],
                  })
                }
              />
            </Form.Item>
          )}
          {node.kind === "sql" ? (
            <>
              <Form.Item
                label={
                  en ? "Copy saved SQL into task" : "从脚本库复制 SQL 到节点"
                }
                extra={
                  en
                    ? "Copies the current version. Later script edits will not affect this node."
                    : "复制脚本的当前版本，后续脚本变更不会影响此节点。"
                }
              >
                <Select
                  showSearch
                  optionFilterProp="label"
                  disabled={!canSQL}
                  value={null}
                  onOpenChange={(open) => {
                    if (open)
                      void sqlRequest<typeof scripts>("/scripts")
                        .then((x) => {
                          setScripts(x);
                          setUnavailable(false);
                        })
                        .catch(() => {
                          setUnavailable(true);
                          setScripts([]);
                        });
                  }}
                  notFoundContent={
                    unavailable
                      ? en
                        ? "Scripts unavailable"
                        : "脚本库暂不可用"
                      : undefined
                  }
                  placeholder={
                    en ? "Select a saved script" : "选择已保存的脚本"
                  }
                  options={scripts.map((s) => ({
                    value: s.id,
                    label: s.name + " · v" + s.version,
                  }))}
                  onChange={(id) => {
                    const v = scripts.find((x) => x.id === id);
                    if (v) updateNode({ manifest: v.sql });
                  }}
                />
              </Form.Item>
              <Alert
                type="info"
                showIcon
                message={
                  en
                    ? "Runs as the triggering user. Statements requiring interactive confirmation are blocked."
                    : "以执行发起人身份运行。需要交互确认的语句将被拦截。"
                }
                description={
                  en
                    ? "After editing, save the schedule again to authorize this version."
                    : "修改工作流后，请重新保存定时计划以确认新版本。"
                }
              />
            </>
          ) : (
            <>
              <Form.Item
                label={en ? "Source template (optional)" : "来源模板（可选）"}
                extra={
                  en
                    ? "Saved workflows freeze the selected template version. Clear to edit independent YAML."
                    : "保存工作流时冻结选中的模板版本；清空后可编辑独立 YAML。"
                }
              >
                <Select
                  allowClear
                  value={node.templateId || undefined}
                  options={templates
                    .filter(
                      (t) => t.namespace === node.namespace && !t.disabled,
                    )
                    .map((t) => ({
                      value: t.id,
                      label: `${t.name} · v${t.version}`,
                    }))}
                  onChange={(templateId) => {
                    const t = templates.find((t) => t.id === templateId);
                    updateNode({
                      templateId: templateId || "",
                      values: {},
                      templateVersion: t?.version,
                      ...(t
                        ? { manifest: t.manifest, parameters: t.parameters }
                        : {}),
                    });
                  }}
                />
              </Form.Item>
              {node.templateId && (
                <Form.Item label={en ? "Template version" : "模板版本"}>
                  <InputNumber
                    min={1}
                    value={node.templateVersion}
                    onChange={(v) => updateNode({ templateVersion: v || 1 })}
                  />
                </Form.Item>
              )}
            </>
          )}
          <Tabs
            items={[
              {
                key: "yaml",
                label:
                  node.kind === "sql" ? "Spark SQL" : "SparkApplication YAML",
                children: (
                  <Input.TextArea
                    className="yaml-editor"
                    readOnly={Boolean(node.templateId)}
                    value={node.manifest}
                    autoSize={{ minRows: 10, maxRows: 26 }}
                    onChange={(e) => updateNode({ manifest: e.target.value })}
                  />
                ),
              },
              {
                key: "params",
                label: en ? "Parameter definitions" : "参数定义",
                children: (
                  <TemplateParametersEditor
                    en={en}
                    defaultsOnly={Boolean(node.templateId)}
                    parameters={node.parameters.map((p) => ({
                      ...p,
                      default: node.values?.[p.name] ?? p.default,
                    }))}
                    onChange={(parameters) =>
                      updateNode({ parameters, values: {} })
                    }
                  />
                ),
              },
            ]}
          />
        </Card>
      )}
    </Form>
  );
}
