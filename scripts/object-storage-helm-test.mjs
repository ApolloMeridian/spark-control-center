import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { parseAllDocuments } from "yaml";

const helm =
  process.env.HELM ||
  (process.platform === "win32" && existsSync(".tools/windows-amd64/helm.exe")
    ? resolve(".tools/windows-amd64/helm.exe")
    : "helm");
const chart = "charts/spark-control-center";
const version = JSON.parse(readFileSync("package.json", "utf8")).version;
const production = `${chart}/examples/values-production.yaml`;
const run = (...args) =>
  execFileSync(helm, args, {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
const manifests = (...args) =>
  parseAllDocuments(
    run(
      "template",
      "spark-console",
      chart,
      "--namespace",
      "spark-console",
      ...args,
    ),
    { version: "1.1" },
  )
    .map((d) => {
      assert.equal(d.errors.length, 0);
      return d.toJS();
    })
    .filter(Boolean);
function assertAnnotationStrings(value, path = "manifest") {
  if (!value || typeof value !== "object") return;
  if (value.annotations && typeof value.annotations === "object") {
    for (const [key, entry] of Object.entries(value.annotations))
      assert.equal(
        typeof entry,
        "string",
        `${path}.annotations.${key} must be a string`,
      );
  }
  for (const [key, child] of Object.entries(value))
    assertAnnotationStrings(child, `${path}.${key}`);
}
const isPlugin = (x) => x.metadata?.name?.endsWith("-object-storage");
const standalone = `${chart}/examples/values-production-s3.yaml`;
run("lint", chart, "-f", standalone);
const standaloneDocs = manifests("-f", standalone);
standaloneDocs.forEach((x) => assertAnnotationStrings(x));
assert(standaloneDocs.some((x) => isPlugin(x) && x.kind === "Deployment"));
assert(
  standaloneDocs.some(
    (x) =>
      x.kind === "Ingress" &&
      x.metadata.annotations["nginx.ingress.kubernetes.io/proxy-body-size"] ===
        "17m",
  ),
);
const standaloneBackend = standaloneDocs.find(
  (x) => x.kind === "Deployment" && x.metadata.name.endsWith("-backend"),
);
assert(standaloneBackend);
const overviewRole = standaloneDocs.find(
  (x) =>
    x.kind === "ClusterRole" && x.metadata.name.endsWith("-overview-nodes"),
);
assert.deepEqual(overviewRole?.rules, [
  { apiGroups: [""], resources: ["nodes"], verbs: ["list"] },
  { apiGroups: [""], resources: ["pods"], verbs: ["list"] },
  { apiGroups: ["metrics.k8s.io"], resources: ["nodes"], verbs: ["list"] },
]);
assert.deepEqual(
  manifests("--set", "overview.resourcePools.includeAllPods=false")
    .find(x => x.kind === "ClusterRole" && x.metadata.name.endsWith("-overview-nodes")).rules,
  [{ apiGroups: [""], resources: ["nodes"], verbs: ["list"] }],
);
assert.throws(() => manifests("--set", "overview.resourcePools.virtualAllocatable.cpu=-1"));
const overviewBinding = standaloneDocs.find(
  (x) =>
    x.kind === "ClusterRoleBinding" &&
    x.roleRef.name === overviewRole.metadata.name,
);
assert.deepEqual(overviewBinding?.subjects, [
  {
    kind: "ServiceAccount",
    name: standaloneBackend.spec.template.spec.serviceAccountName,
    namespace: "spark-console",
  },
]);
const customPools = manifests(
  "--set-json",
  'overview.resourcePools.virtualAllocatable={"cpu":160,"memoryGiB":640}',
  "--set",
  "overview.resourcePools.autoDetectVirtualNodes=false",
  "--set-json",
  'overview.resourcePools.fixedMatchLabels={"capacity.example.org/pool":"fixed"}',
  "--set-json",
  'overview.resourcePools.elasticMatchLabels=[{"capacity.example.org/pool":"elastic"}]',
);
const poolEnv = customPools.find(
  (x) => x.kind === "Deployment" && x.metadata.name.endsWith("-backend"),
).spec.template.spec.containers[0].env;
assert.deepEqual(JSON.parse(poolEnv.find(e => e.name === "OVERVIEW_VIRTUAL_ALLOCATABLE").value), {cpu:160,memoryGiB:640});
assert.equal(
  poolEnv.find((e) => e.name === "OVERVIEW_AUTO_DETECT_VIRTUAL_NODES").value,
  "false",
);
assert.deepEqual(
  JSON.parse(
    poolEnv.find((e) => e.name === "OVERVIEW_FIXED_NODE_LABELS").value,
  ),
  { "capacity.example.org/pool": "fixed" },
);
assert.deepEqual(
  JSON.parse(
    poolEnv.find((e) => e.name === "OVERVIEW_ELASTIC_NODE_LABELS").value,
  ),
  [{ "capacity.example.org/pool": "elastic" }],
);
assert(
  !manifests("--set", "overview.resourcePools.enabled=false").some((x) =>
    x.metadata.name.endsWith("-overview-nodes"),
  ),
);
assert(
  !standaloneBackend.spec.template.spec.containers[0].env.some(
    (e) => e.name === "AUTH_INITIAL_ADMIN_PASSWORD",
  ),
  "OIDC-only installation must not require an initial administrator Secret",
);
const standaloneConfiguration = JSON.parse(
  standaloneDocs.find((x) => x.kind === "ConfigMap" && isPlugin(x)).data[
    "config.json"
  ],
);
assert.equal(standaloneConfiguration.connections[0].provider, "s3");
const annotationDocs = manifests(
  "-f",
  standalone,
  "-f",
  "scripts/fixtures/helm-annotations.yaml",
);
annotationDocs.forEach((x) => assertAnnotationStrings(x));
const annotationIngress = annotationDocs.find((x) => x.kind === "Ingress");
for (const keyword of ["off", "on", "true", "false", "yes", "no"])
  assert.equal(
    annotationIngress.metadata.annotations[`qa.example/${keyword}`],
    keyword,
  );
assert.equal(
  annotationIngress.metadata.annotations["qa.example/number"],
  "600",
);
assert.equal(
  annotationIngress.metadata.annotations[
    "nginx.ingress.kubernetes.io/proxy-buffering"
  ],
  "off",
);
assert.equal(
  annotationIngress.metadata.annotations[
    "nginx.ingress.kubernetes.io/proxy-request-buffering"
  ],
  "off",
);
assert.throws(
  () =>
    run(
      "template",
      "spark-console",
      chart,
      "-f",
      standalone,
      "-f",
      "scripts/fixtures/helm-annotations-invalid.yaml",
    ),
  /Invalid type|must be a string|got [^,\n]+, want string/,
);
const annotationPaths = [
  "ingress.annotations",
  "service.annotations",
  "serviceAccount.annotations",
  "podAnnotations",
  "backend.podAnnotations",
  "backend.serviceAccount.annotations",
  "objectStorage.serviceAccount.annotations",
];
for (const path of annotationPaths)
  for (const value of ["false", "600"])
    assert.throws(
      () =>
        run(
          "template",
          "spark-console",
          chart,
          "-f",
          standalone,
          "--set",
          `${path}.qa=${value}`,
        ),
      /Invalid type|must be a string|got [^,\n]+, want string/,
    );
if (run("template", "--help").includes("--skip-schema-validation"))
  assert.throws(
    () =>
      run(
        "template",
        "spark-console",
        chart,
        "-f",
        standalone,
        "-f",
        "scripts/fixtures/helm-annotations-invalid.yaml",
        "--skip-schema-validation",
      ),
    /metadata annotation.*must be a string/,
  );
for (const files of [[], ["-f", production]]) {
  run("lint", chart, ...files);
  const docs = manifests(...files);
  docs.forEach((x) => assertAnnotationStrings(x));
  assert.equal(
    docs.filter(isPlugin).length,
    0,
    "disabled plugin must not create any resources",
  );
  assert(
    !JSON.stringify(docs).includes("spark-control-center-object-storage:"),
    "disabled plugin must not pull its image",
  );
}
for (const provider of ["s3", "gke", "wif"]) {
  const flags = [
    "-f",
    production,
    "-f",
    `${chart}/examples/values-object-storage-${provider}.yaml`,
  ];
  run("lint", chart, ...flags);
  const docs = manifests(...flags);
  docs.forEach((x) => assertAnnotationStrings(x));
  const deployment = docs.find((x) => isPlugin(x) && x.kind === "Deployment");
  assert(deployment);
  const [storage, decoder] = deployment.spec.template.spec.containers;
  assert.equal(decoder.name, "preview-decoder");
  assert.equal(decoder.image, storage.image);
  assert.equal(decoder.command.at(-1), "serve");
  assert.equal(decoder.securityContext.runAsUser, storage.securityContext.runAsUser);
  assert.equal(decoder.securityContext.readOnlyRootFilesystem, true);
  assert.equal(decoder.resources.limits.memory, "256Mi");
  assert.equal(storage.env.find(x => x.name === "STORAGE_PREVIEW_MODE").value, "socket");
  assert.equal(decoder.env.some(x => x.valueFrom), false);
  assert.deepEqual(decoder.volumeMounts.map(x => x.name), ["preview-socket"]);
  assert.equal(
    deployment.spec.template.spec.automountServiceAccountToken,
    false,
  );
  assert.equal(
    deployment.spec.template.spec.containers[0].securityContext
      .readOnlyRootFilesystem,
    true,
  );
  assert(
    !docs.some(
      (x) =>
        isPlugin(x) &&
        ["Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding"].includes(
          x.kind,
        ),
    ),
    "plugin must not inherit Kubernetes RBAC",
  );
  const cfg = docs.find((x) => isPlugin(x) && x.kind === "ConfigMap");
  const settings = JSON.parse(cfg.data["config.json"]);
  assert(settings.connections.length);
  if (provider === "wif")
    assert(
      deployment.spec.template.spec.volumes.some((x) =>
        x.projected?.sources.some((s) => s.serviceAccountToken?.audience),
      ),
    );
  if (provider === "s3") {
    assert(deployment.spec.template.spec.volumes.some((x) => x.secret));
    assert(!JSON.stringify(cfg).includes("secret-key-value"));
  }
}
const s3 = [
  "-f",
  production,
  "-f",
  `${chart}/examples/values-object-storage-s3.yaml`,
];
const configurable = manifests(
  ...s3,
  "--set",
  "objectStorage.limits.textMaxBytes=2097152",
  "--set", "objectStorage.limits.previewDecodeMemoryMiB=128",
);
const configured = JSON.parse(
  configurable.find((x) => isPlugin(x) && x.kind === "ConfigMap").data[
    "config.json"
  ],
);
assert.equal(configured.textMaxBytes, 2097152);
assert.equal(configured.previewDecodeMemoryMiB, 128);
assert(!Object.hasOwn(configured, "downloadAudit"));
const sqlFlags = [...s3, "-f", `${chart}/examples/values-sql-minio.yaml`];
const sqlDocs = manifests(...sqlFlags);
const sqlDeployment = sqlDocs.find(
  (doc) => doc.kind === "Deployment" && doc.metadata.name.endsWith("-sql"),
);
const sqlEnv = Object.fromEntries(
  sqlDeployment.spec.template.spec.containers[0].env.map((entry) => [
    entry.name,
    entry.valueFrom?.secretKeyRef ?? entry.value,
  ]),
);
assert.deepEqual(sqlEnv.SQL_SIGNING_KEY, {
  name: "spark-console-storage-signing",
  key: "signing-key",
});
assert.equal(sqlEnv.DATABASE_PASSWORD.name, "spark-postgres-secret");
assert.deepEqual(sqlEnv.SQL_POLARIS_CLIENT_SECRET, {
  name: sqlEnv.DATABASE_PASSWORD.name,
  key: "POLARIS_CLIENT_SECRET",
});
assert(!Object.keys(sqlEnv).some((name) => /SQL_(RESULTS|IDENTITIES|DATABASE_DSN)/.test(name)));
const sqlResultLocation = (docs) =>
  JSON.parse(
    docs.find((doc) => doc.kind === "ConfigMap" && isPlugin(doc)).data[
      "config.json"
    ],
  ).sqlResults;
assert.deepEqual(sqlResultLocation(sqlDocs), {
  connection: "minio",
  bucket: "spark-artifacts",
  prefix: "spark-console-sql/",
});
assert.deepEqual(
  sqlResultLocation(manifests(...sqlFlags, "--set", "sql.enabled=false")),
  sqlResultLocation(sqlDocs),
);
assert.throws(
  () => manifests(...sqlFlags, "--set", "sql.results.bucket=unconfigured"),
  /sql.results.bucket must be listed in the selected objectStorage connection/,
);
assert.throws(
  () => manifests(...sqlFlags, "--set", "sql.results.prefix=relative"),
  /sql.results requires a connection, bucket and non-empty slash-terminated prefix/,
);
const gcsSql = manifests(
  "-f",
  production,
  "-f",
  `${chart}/examples/values-object-storage-gke.yaml`,
  "-f",
  `${chart}/examples/values-sql-minio.yaml`,
  "--set",
  "sql.results.connection=gcs,sql.results.bucket=spark-artifacts-example",
);
assert.deepEqual(sqlResultLocation(gcsSql), {
  connection: "gcs",
  bucket: "spark-artifacts-example",
  prefix: "spark-console-sql/",
});
for (const flags of [
  ["--set", "objectStorage.internalAuth.existingSecret="],
  ["--set", "objectStorage.connections[0].s3.credentialsSecret="],
  ["--set", "objectStorage.connections[0].gcs.authMode=gkeWif"],
  ["--set", "objectStorage.limits.textMaxBytes=8388609"],
  ["--set", "objectStorage.limits.textMaxBytes=1023"],
  ["--set", "objectStorage.limits.previewDecodeMemoryMiB=31"],
  ["--set", "objectStorage.limits.previewDecodeMemoryMiB=385"],
  ["--set", "backend.enabled=false"],
  ["--set", "runtimeConfig.dataMode=mock"],
]) {
  assert.throws(
    () => run("template", "spark-console", chart, ...s3, ...flags),
    `invalid configuration accepted: ${flags.join(" ")}`,
  );
}
mkdirSync(".qa", { recursive: true });
const isolated = manifests(
  "-f",
  standalone,
  "--set",
  "networkPolicy.enabled=true",
  "--set",
  "backend.publicURL=https://console.example.test",
);
const backendPolicy = isolated.find(
  (x) => x.kind === "NetworkPolicy" && x.metadata.name.endsWith("-backend"),
);
assert(backendPolicy);
assert.equal(
  backendPolicy.spec.ingress[0].from[0].podSelector.matchLabels[
    "app.kubernetes.io/component"
  ],
  "frontend",
);
const isolatedBackend = isolated.find(
  (x) => x.kind === "Deployment" && x.metadata.name.endsWith("-backend"),
);
assert.equal(
  isolatedBackend.spec.template.spec.containers[0].env.find(
    (x) => x.name === "PUBLIC_URL",
  ).value,
  "https://console.example.test",
);
const isolatedStorage = isolated.find(
  (x) => x.kind === "Deployment" && isPlugin(x),
);
assert.equal(isolatedStorage.spec.template.spec.securityContext.fsGroup, 65532);
assert(
  isolatedStorage.spec.template.spec.volumes.some(
    (x) => x.name === "transfer-tmp" && x.emptyDir.sizeLimit === "256Mi",
  ),
);
assert.throws(() =>
  run(
    "template",
    "spark-console",
    chart,
    "-f",
    standalone,
    "--set",
    "oidc.redirectURL=",
  ),
);
console.log(run("package", chart, "--destination", ".qa").trim());
assert.equal(
  parseAllDocuments(run("show", "chart", chart))[0].toJS().version,
  version,
);
const packagedValues = run(
  "show",
  "values",
  `.qa/spark-control-center-${version}.tgz`,
);
assert.match(packagedValues, /dataMode: api/);
assert.match(packagedValues, /mode: local/);
assert(!packagedValues.includes("Asia/Shanghai"));
assert(!packagedValues.includes("automatic.local"));
assert(!/10\.0\.32\./.test(packagedValues));
assert(
  packagedValues.indexOf("objectStorage:") > packagedValues.indexOf("backend:"),
);
const kyuubi = "charts/kyuubi";
const kyuubiValues = `${kyuubi}/examples/values-spark-console.yaml`;
const kyuubiDocs = parseAllDocuments(run("template", "kyuubi-scc", kyuubi, "-n", "kyuubi-scc", "-f", kyuubiValues,
  "--set-json", 'args=["./bin/kyuubi","run"]')).map((doc) => doc.toJS()).filter(Boolean);
const kyuubiPod = kyuubiDocs.find((doc) => doc.kind === "StatefulSet").spec.template.spec;
assert.deepEqual(kyuubiPod.containers[0].args, ["./bin/kyuubi", "run"]);
assert.equal(kyuubiPod.serviceAccountName, "kyuubi");
assert(kyuubiDocs.some((doc) => doc.kind === "ServiceAccount" && doc.metadata.name === "kyuubi"));
assert(kyuubiDocs.some((doc) => doc.kind === "RoleBinding" && doc.subjects.some((subject) =>
  subject.name === "kyuubi" && subject.namespace === "kyuubi-scc")));
run("lint", kyuubi, "-f", kyuubiValues);
console.log(
  "PASS: storage and SQL chart resources, dedicated Kyuubi arguments and service account, and console chart packaging.",
);
