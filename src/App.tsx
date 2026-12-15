import { ConfigProvider, App as AntApp, Spin } from "antd";
import zhCN from "antd/locale/zh_CN";
import enUS from "antd/locale/en_US";
import { createBrowserRouter, RouterProvider, Navigate, Outlet, Route, Routes } from "react-router-dom";
import { AuthProvider, useAuth } from "./auth";
import { I18nProvider, useI18n } from "./i18n";
import { AppShell } from "./components/AppShell";
import { LoginPage } from "./pages/LoginPage";

import { ApplicationsPage } from "./pages/ApplicationsPage";

import { SparkUIPage } from "./pages/SparkUIPage";

import { ProfilePage } from "./pages/ProfilePage";

import { runtimeConfig } from "./runtimeConfig";
import { hasPermission, type Capability } from "./permissions";
import { NavigationGuard } from "./unsaved";
import { lazy, Suspense, useState } from "react";
const WorkflowsPage = lazy(() =>
  import("./pages/WorkflowsPage").then((m) => ({ default: m.WorkflowsPage })),
);
const ApplicationDetailPage = lazy(() =>
  import("./pages/ApplicationDetailPage").then((m) => ({ default: m.ApplicationDetailPage })),
);
const AlertsPage = lazy(() => import("./pages/AlertsPage").then((m) => ({ default: m.AlertsPage })));
const TemplatesPage = lazy(() =>
  import("./pages/TemplatesPage").then((m) => ({ default: m.TemplatesPage })),
);
const OverviewPage = lazy(() =>
  import("./pages/OverviewPage").then((m) => ({ default: m.OverviewPage })),
);
const UsersPage = lazy(() => import("./pages/UsersPage").then((m) => ({ default: m.UsersPage })));
const SubmitApplicationPage = lazy(() =>
  import("./pages/SubmitApplicationPage").then((m) => ({ default: m.SubmitApplicationPage })),
);
const AuditPage = lazy(() => import("./pages/AuditPage").then((m) => ({ default: m.AuditPage })));
const ObjectStoragePage = lazy(() => import("./pages/ObjectStoragePage"));
const SqlPage = lazy(() => import("./pages/SqlPage"));

function ProtectedRoute() {
  const { session, loading } = useAuth();
  if (loading)
    return (
      <div className="auth-loading">
        <Spin size="large" />
      </div>
    );
  return session ? <Outlet /> : <Navigate to="/login" replace />;
}

function AdminRoute() {
  const { session } = useAuth();
  return session?.role === "admin" ? <Outlet /> : <Navigate to="/overview" replace />;
}

function PermissionRoute({
  capability,
  children,
}: {
  capability: Capability;
  children: React.ReactNode;
}) {
  const { session } = useAuth();
  const flags: Partial<Record<Capability, boolean>> = {
    templatesRead: runtimeConfig.features.templates,
    alertsRead: runtimeConfig.features.alerts,
    workflowsRead: runtimeConfig.features.workflows,
    submit: runtimeConfig.features.submit,
  };
  return flags[capability] !== false && hasPermission(session, capability) ? (
    children
  ) : (
    <Navigate to="/overview" replace />
  );
}

function LocalAccountRoute() {
  return runtimeConfig.auth.mode === "local" ? <Outlet /> : <Navigate to="/overview" replace />;
}

function ConsoleRoutes() {
  return (
    <NavigationGuard>
      <Suspense
        fallback={
          <div className="auth-loading">
            <Spin />
          </div>
        }
      >
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route element={<ProtectedRoute />}>
            <Route element={<AppShell />}>
              <Route path="/overview" element={<OverviewPage />} />
              {runtimeConfig.features.sql && (
                <Route
                  path="/sql"
                  element={
                    <PermissionRoute capability="sqlQuery">
                      <Suspense fallback={<Spin />}>
                        <SqlPage />
                      </Suspense>
                    </PermissionRoute>
                  }
                />
              )}
              <Route
                path="/object-storage"
                element={
                  runtimeConfig.features.objectStorage ? (
                    <PermissionRoute capability="objectStorage">
                      <Suspense fallback={<Spin />}>
                        <ObjectStoragePage />
                      </Suspense>
                    </PermissionRoute>
                  ) : (
                    <Navigate to="/overview" replace />
                  )
                }
              />
              <Route path="/applications" element={<ApplicationsPage />} />
              <Route path="/applications/:namespace/:name" element={<ApplicationDetailPage />} />
              <Route
                path="/applications/:namespace/:name/spark-ui"
                element={
                  runtimeConfig.features.sparkUi ? <SparkUIPage /> : <Navigate to="/overview" replace />
                }
              />
              <Route
                path="/templates"
                element={
                  <PermissionRoute capability="templatesRead">
                    <TemplatesPage />
                  </PermissionRoute>
                }
              />
              <Route
                path="/alerts"
                element={
                  <PermissionRoute capability="alertsRead">
                    <AlertsPage />
                  </PermissionRoute>
                }
              />
              <Route
                path="/projects"
                element={
                  <PermissionRoute capability="workflowsRead">
                    <WorkflowsPage />
                  </PermissionRoute>
                }
              />
              <Route
                path="/schedules"
                element={
                  <PermissionRoute capability="workflowsRead">
                    <WorkflowsPage />
                  </PermissionRoute>
                }
              />
              <Route
                path="/workflow-history"
                element={
                  <PermissionRoute capability="workflowsRead">
                    <WorkflowsPage />
                  </PermissionRoute>
                }
              />
              <Route
                path="/submit"
                element={
                  <PermissionRoute capability="submit">
                    <SubmitApplicationPage />
                  </PermissionRoute>
                }
              />
              <Route element={<LocalAccountRoute />}>
                <Route path="/profile" element={<ProfilePage />} />
              </Route>
              <Route element={<AdminRoute />}>
                <Route
                  path="/audit"
                  element={
                    runtimeConfig.features.audit ? <AuditPage /> : <Navigate to="/overview" replace />
                  }
                />
                <Route path="/users" element={<UsersPage />} />
              </Route>
            </Route>
          </Route>
          <Route path="*" element={<Navigate to="/overview" replace />} />
        </Routes>
      </Suspense>
    </NavigationGuard>
  );
}
function ThemedApp() {
  const [router] = useState(() => createBrowserRouter([{ path: "*", element: <ConsoleRoutes /> }]));
  const { locale } = useI18n();
  return (
    <ConfigProvider
      locale={locale === "zh-CN" ? zhCN : enUS}
      theme={{
        token: {
          colorPrimary: "#2868f0",
          colorSuccess: "#12a878",
          colorWarning: "#e5a11a",
          colorError: "#e44c55",
          borderRadius: 8,
          colorBgLayout: "#f3f6fa",
          fontFamily: 'Inter, "Segoe UI", "PingFang SC", sans-serif',
        },
        components: {
          Layout: { siderBg: "#10213d", headerBg: "#ffffff" },
          Table: { headerBg: "#f6f8fb", headerColor: "#526079" },
        },
      }}
    >
      <AntApp>
        <RouterProvider router={router} />
      </AntApp>
    </ConfigProvider>
  );
}

export function App() {
  return (
    <I18nProvider>
      <AuthProvider>
        <ThemedApp />
      </AuthProvider>
    </I18nProvider>
  );
}
