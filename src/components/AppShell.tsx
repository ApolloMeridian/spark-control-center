import { hasPermission } from "../permissions";
import { DatabaseOutlined } from "@ant-design/icons";
import {
  HistoryOutlined,
  ScheduleOutlined,
  PartitionOutlined,
  AlertOutlined,
  AppstoreOutlined,
  AuditOutlined,
  CloudServerOutlined,
  DeploymentUnitOutlined,
  FileAddOutlined,
  GlobalOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  SnippetsOutlined,
  TeamOutlined,
  UserOutlined,
} from "@ant-design/icons";
import { Avatar, Button, Dropdown, Layout, Menu, Select, Space, Tag, Typography } from "antd";
import { useEffect, useMemo, useState } from "react";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import { useAuth } from "../auth";
import { useI18n } from "../i18n";
import { runtimeConfig } from "../runtimeConfig";
import type { Locale, UserRole } from "../types";

const { Header, Sider, Content } = Layout;

export function AppShell() {
  const [collapsed, setCollapsed] = useState(() => window.innerWidth < 1100);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const location = useLocation();
  const navigate = useNavigate();
  const { session, logout, setRole } = useAuth();
  const { t, locale, setLocale } = useI18n();
  const visibleNamespaces = session?.namespaces?.length
    ? runtimeConfig.cluster.namespaces.filter((value) => session.namespaces.includes(value))
    : runtimeConfig.cluster.namespaces;
  useEffect(() => {
    const onResize = () => window.innerWidth < 960 && setCollapsed(true);
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);
  const scoped = ["/overview", "/applications", "/alerts", "/templates"].includes(location.pathname);
  const storageKey = JSON.stringify([
    "namespace",
    runtimeConfig.cluster.name,
    session?.tenantId,
    session?.id,
  ]);
  const params = new URLSearchParams(location.search);
  const requested = params.get("namespace") ?? localStorage.getItem(storageKey) ?? "";
  const namespace = scoped && visibleNamespaces.includes(requested) ? requested : "";
  const setNamespace = (next = "") => {
    localStorage.setItem(storageKey, next);
    if (next) params.set("namespace", next);
    else params.delete("namespace");
    params.delete("page");
    navigate({ search: params.toString() }, { replace: true, state: location.state });
  };
  useEffect(() => {
    if (scoped) localStorage.setItem(storageKey, namespace);
  }, [namespace, storageKey, scoped]);
  const selected = ["/sql", "/object-storage", "/projects", "/schedules", "/workflow-history"].includes(
    location.pathname,
  )
    ? location.pathname
    : location.pathname.startsWith("/applications")
      ? "/applications"
      : location.pathname.startsWith("/templates")
        ? "/templates"
        : location.pathname.startsWith("/alerts")
          ? "/alerts"
          : location.pathname.startsWith("/submit")
            ? "/submit"
            : location.pathname.startsWith("/audit")
              ? "/audit"
              : location.pathname.startsWith("/users")
                ? "/users"
                : "/overview";
  const menuItems = useMemo(
    () => [
      { key: "/overview", icon: <AppstoreOutlined />, label: t("overview") },
      { key: "/applications", icon: <DeploymentUnitOutlined />, label: t("applications") },
      ...(runtimeConfig.features.sql && hasPermission(session, "sqlQuery")
        ? [
            {
              key: "/sql",
              icon: <DatabaseOutlined />,
              label: locale === "en-US" ? "SQL workspace" : "SQL 工作台",
            },
          ]
        : []),
      ...(runtimeConfig.features.objectStorage && hasPermission(session, "objectStorage")
        ? [
            {
              key: "/object-storage",
              icon: <CloudServerOutlined />,
              label: locale === "en-US" ? "Object storage" : "对象存储",
            },
          ]
        : []),
      ...(runtimeConfig.features.workflows && hasPermission(session, "workflowsRead")
        ? [
            {
              key: "/projects",
              icon: <PartitionOutlined />,
              label: locale === "en-US" ? "Projects & workflows" : "项目与工作流",
            },
            {
              key: "/schedules",
              icon: <ScheduleOutlined />,
              label: locale === "en-US" ? "Schedules" : "定时调度",
            },
            {
              key: "/workflow-history",
              icon: <HistoryOutlined />,
              label: locale === "en-US" ? "Execution history" : "执行历史",
            },
          ]
        : []),
      ...(runtimeConfig.features.templates && hasPermission(session, "templatesRead")
        ? [
            {
              key: "/templates",
              icon: <SnippetsOutlined />,
              label: locale === "en-US" ? "Templates" : "作业模板",
            },
          ]
        : []),
      ...(runtimeConfig.features.alerts && hasPermission(session, "alertsRead")
        ? [
            {
              key: "/alerts",
              icon: <AlertOutlined />,
              label: locale === "en-US" ? "Alerts" : "告警中心",
            },
          ]
        : []),
      ...(runtimeConfig.features.submit && hasPermission(session, "submit")
        ? [{ key: "/submit", icon: <FileAddOutlined />, label: t("submitApplication") }]
        : []),
      ...(runtimeConfig.features.audit && session?.role === "admin"
        ? [{ key: "/audit", icon: <AuditOutlined />, label: t("audit") }]
        : []),
      ...(session?.role === "admin"
        ? [{ key: "/users", icon: <TeamOutlined />, label: t("userManagement") }]
        : []),
    ],
    [session, t, locale],
  );
  return (
    <Layout className="app-layout">
      <Sider width={236} collapsedWidth={72} collapsed={collapsed} trigger={null} className="app-sider">
        <div className="brand" onClick={() => navigate("/overview")}>
          <div className="brand-mark">
            <span />
          </div>
          {!collapsed && (
            <div>
              <strong>Spark</strong>
              <small>Control Center</small>
            </div>
          )}
        </div>
        <div className="environment-pill">
          <span className="live-dot" />
          {!collapsed && (runtimeConfig.dataMode === "mock" ? t("mocked") : runtimeConfig.cluster.name)}
        </div>
        <Menu
          theme="dark"
          mode="inline"
          selectedKeys={[selected]}
          items={menuItems}
          onClick={({ key }) => navigate(key)}
        />
      </Sider>
      <Layout>
        <Header className="topbar">
          <Button
            type="text"
            className="collapse-button"
            icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
            onClick={() => setCollapsed(!collapsed)}
          />
          <div className="topbar-context">
            <Space size={8}>
              <CloudServerOutlined className="context-icon" />
              <Typography.Text type="secondary">{t("cluster")}</Typography.Text>
              <strong>{runtimeConfig.cluster.name}</strong>
            </Space>
            {scoped && (
              <Select
                aria-label={t("namespace")}
                className="namespace-select"
                value={namespace}
                onChange={setNamespace}
                options={[
                  { value: "", label: t("allNamespaces") },
                  ...visibleNamespaces.map((value) => ({ value, label: value })),
                ]}
              />
            )}
          </div>
          <div className="topbar-actions">
            <Select
              aria-label={t("language")}
              value={locale}
              onChange={(value: Locale) => setLocale(value)}
              suffixIcon={<GlobalOutlined />}
              options={[
                { value: "zh-CN", label: "中文" },
                { value: "en-US", label: "EN" },
              ]}
            />
            <Dropdown
              placement="bottomRight"
              open={userMenuOpen}
              onOpenChange={setUserMenuOpen}
              menu={{
                items: [
                  {
                    key: "label",
                    label: (
                      <Typography.Text type="secondary">
                        {t("role")}: {session?.role}
                      </Typography.Text>
                    ),
                    disabled: true,
                  },
                  ...(runtimeConfig.auth.mode === "mock"
                    ? (["viewer", "admin"] as UserRole[]).map((role) => ({
                        key: role,
                        label: role,
                        icon: session?.role === role ? <span className="menu-check">✓</span> : <span />,
                      }))
                    : []),
                  ...(runtimeConfig.auth.mode === "local"
                    ? [{ key: "profile", label: t("myProfile"), icon: <UserOutlined /> }]
                    : []),
                  { type: "divider" },
                  { key: "logout", label: t("signOut"), icon: <LogoutOutlined />, danger: true },
                ],
                onClick: ({ key }) => {
                  setUserMenuOpen(false);
                  if (key === "logout") {
                    void logout().then(() => navigate("/login"));
                  } else if (key === "profile") navigate("/profile");
                  else if (key !== "label") setRole(key as UserRole);
                },
              }}
            >
              <Button type="text" className="user-button">
                <Avatar size={30} icon={<UserOutlined />} />
                <span className="user-copy">
                  <b>{session?.displayName || session?.username}</b>
                  <Tag bordered={false}>{session?.role}</Tag>
                </span>
              </Button>
            </Dropdown>
          </div>
        </Header>
        <Content className="page-content">
          <Outlet
            key={storageKey + (location.pathname === "/applications" ? "" : namespace)}
            context={{ namespace: namespace || undefined, setNamespace }}
          />
        </Content>
      </Layout>
    </Layout>
  );
}
