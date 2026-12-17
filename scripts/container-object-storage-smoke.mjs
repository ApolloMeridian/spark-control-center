import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { promisify } from "node:util";
import { randomBytes } from "node:crypto";
import { mkdir, writeFile } from "node:fs/promises";
import { resolve } from "node:path";
import { readFileSync } from "node:fs";
import { ensureMinIOFixture } from "./minio-fixture.mjs";

const version =
  process.env.QA_VERSION ||
  JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8"))
    .version;
execFileSync("docker", [
  "run", "--rm", "-i", "--read-only", "--memory=256m", "--network=none",
  "--entrypoint", "python", `spark-control-center-object-storage:${version}`, "-",
], {
  input: readFileSync(new URL("./preview-test.py", import.meta.url)),
  stdio: ["pipe", "inherit", "inherit"],
});

const minioImage = ensureMinIOFixture();
const prefix = `spark-storage-container-${randomBytes(4).toString("hex")}`;
const password = randomBytes(24).toString("hex");
const signing = randomBytes(32).toString("hex");
const containers = [];
const dockerAsync = promisify(execFile);
let network, socketVolume;
let cookie = "";
const docker = (...args) =>
  execFileSync("docker", args, {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  }).trim();
const run = (...args) => {
  const id = docker(
    "run",
    "-d",
    "--label",
    `spark-console.qa=${prefix}`,
    ...args,
  );
  containers.push(id);
  return id;
};
const port = (id, p) =>
  JSON.parse(docker("inspect", id))[0].NetworkSettings.Ports[`${p}/tcp`][0]
    .HostPort;
const wait = async (fn) => {
  for (let i = 0; i < 60; i++) {
    try {
      const x = await fn();
      if (x) return x;
    } catch {}
    await new Promise((r) => setTimeout(r, 1000));
  }
  throw new Error("Readiness timeout");
};
const remove = (id) => {
  const c = JSON.parse(docker("inspect", id))[0];
  assert.equal(c.Config.Labels["spark-console.qa"], prefix);
  docker("rm", "-f", id);
  containers.splice(containers.indexOf(id), 1);
};
let origin = "";
async function api(path, method = "GET", body, headers = {}) {
  const response = await fetch(`${origin}/api/v1${path}`, {
    method,
    headers: {
      Cookie: cookie,
      "X-Requested-With": "SparkControlCenter",
      ...(typeof body === "string"
        ? { "Content-Type": "application/json" }
        : {}),
      ...headers,
    },
    body,
  });
  const value = await response.json();
  if (!response.ok)
    throw new Error(`${response.status}: ${JSON.stringify(value)}`);
  return value;
}
const obj = (key, bucket = "spark-artifacts") =>
  `?${new URLSearchParams({ connection: "minio", bucket, key })}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// Node/Undici can unref a readiness socket while Docker is restarting. Keep the
// harness alive until finally runs, and bound each readiness request explicitly.
const keepAlive = setInterval(() => {}, 1000);
try {
  network = docker("network", "create", prefix);
  const db = run(
    "--name",
    `${prefix}-pg`,
    "--network",
    network,
    "--network-alias",
    "qa-postgres",
    "-e",
    "POSTGRES_USER=spark_test",
    "-e",
    `POSTGRES_PASSWORD=${password}`,
    "-e",
    "POSTGRES_DB=spark_test",
    "postgres:15-alpine",
  );
  await wait(() =>
    docker("exec", db, "pg_isready", "-U", "spark_test").includes(
      "accepting connections",
    ),
  );
  const kube = run(
    "--name",
    `${prefix}-kube`,
    "--network",
    network,
    "--network-alias",
    "qa-kube",
    "--mount",
    `type=bind,source=${resolve("scripts/fixtures/workflow-kubernetes.mjs")},target=/fixture.mjs,readonly`,
    "node:22-alpine",
    "node",
    "/fixture.mjs",
  );
  const minio = run(
    "--name",
    `${prefix}-minio`,
    "--network",
    network,
    "--network-alias",
    "qa-minio",
    "-e",
    "MINIO_ROOT_USER=storage-test",
    "-e",
    `MINIO_ROOT_PASSWORD=${password}`,
    minioImage,
    "server",
    "/data",
  );
  const coreArgs = [
    "--name",
    `${prefix}-core`,
    "--network",
    network,
    "--network-alias",
    "qa-core",
    "-p",
    "127.0.0.1::8081",
    "-e",
    "KUBERNETES_API_URL=http://qa-kube:8080",
    "-e",
    "KUBERNETES_BEARER_TOKEN=qa-fixture",
    "-e",
    "WATCH_NAMESPACES=spark",
    "-e",
    "PROMETHEUS_URL=http://qa-kube:8080",
    "-e",
    "DATABASE_HOST=qa-postgres",
    "-e",
    "DATABASE_NAME=spark_test",
    "-e",
    "DATABASE_USERNAME=spark_test",
    "-e",
    `DATABASE_PASSWORD=${password}`,
    "-e",
    "AUTH_INITIAL_ADMIN_USERNAME=qa-admin",
    "-e",
    `AUTH_INITIAL_ADMIN_PASSWORD=${password}`,
    "-e",
    "AUTH_BCRYPT_COST=10",
    "-e",
    "WORKFLOW_SCHEDULER_ENABLED=false",
    "-e",
    "OBJECT_STORAGE_ENABLED=true",
    "-e",
    "OBJECT_STORAGE_URL=http://qa-storage:8082",
    "-e",
    `OBJECT_STORAGE_SIGNING_KEY=${signing}`,
    `spark-control-center-backend:${version}`,
  ];
  const core = run(...coreArgs);
  const corePort = port(core, 8081);
  await wait(
    async () =>
      (
        await fetch(`http://127.0.0.1:${corePort}/readyz`, {
          signal: AbortSignal.timeout(3000),
        })
      ).ok,
  );
  const fixtureDir = resolve(".qa", prefix);
  await mkdir(fixtureDir, { recursive: true });
  await writeFile(resolve(fixtureDir, "access-key"), "storage-test");
  await writeFile(resolve(fixtureDir, "secret-key"), password);
  const config = {
    connections: [
      {
        id: "minio",
        name: "MinIO integration",
        provider: "s3",
        buckets: ["spark-artifacts", "secondary-artifacts"],
        s3: {
          endpoint: "http://qa-minio:9000",
          region: "us-east-1",
          forcePathStyle: true,
          conditionalWrites: true,
          accessKeyFile: "/fixtures/access-key",
          secretKeyFile: "/fixtures/secret-key",
        },
      },
    ],
    bootstrapGrants: [
      {
        username: "qa-admin",
        tenantId: "admin",
        connection: "minio",
        bucket: "spark-artifacts",
        allBuckets: true,
        prefix: "team/a/",
        actions: [
          "list",
          "read",
          "download",
          "upload",
          "edit",
          "delete",
          "copy-source",
          "copy-destination",
        ],
      },
    ],
    requestsPerMinute: 600,
  };
  await writeFile(resolve(fixtureDir, "config.json"), JSON.stringify(config));
  // The API container cannot execute Python. Only the credential-free
  // decoder has the interpreter, as a regression test for spawn failures.
  socketVolume = docker("volume", "create", "--opt", "type=tmpfs", "--opt", "device=tmpfs",
    "--opt", "o=uid=65532,gid=65532,mode=0700,size=1m", prefix);
  const shared = "type=volume,source=" + socketVolume + ",target=/run/scc-preview";
  const decoder = run("--name", prefix + "-decoder", "--network=none", "--user=65532:65532",
    "--cap-drop=ALL", "--read-only", "--security-opt=no-new-privileges", "--memory=256m",
    "--mount", shared, "-e", "OPENBLAS_NUM_THREADS=1", "-e", "OMP_NUM_THREADS=1",
    "-e", "ARROW_DEFAULT_MEMORY_POOL=system", "-e", "PREVIEW_DECODE_MIB=72",
    "--entrypoint", "/usr/local/bin/python3", "spark-control-center-object-storage:" + version,
    "-I", "-B", "/preview.py", "serve");
  await wait(() => docker("logs", decoder).includes("preview decoder ready"));
  execFileSync("docker", [
    "run", "--rm", "-i", "--network=none", "--memory=256m", "--read-only",
    "--mount", shared + ",readonly", "--entrypoint", "python",
    "spark-control-center-object-storage:" + version, "-", "socket",
  ], {
    input: readFileSync(new URL("./preview-test.py", import.meta.url)),
    stdio: ["pipe", "inherit", "inherit"],
  });
  const storageArgs = [
    "--name",
    `${prefix}-plugin`,
    "--network",
    network,
    "--network-alias",
    "qa-storage",
    "--user", "65532:65532",
    "--cap-drop=ALL",
    "--read-only",
    "--security-opt=no-new-privileges",
    "--tmpfs", "/tmp:rw,size=256m",
    "--tmpfs", "/usr/local/bin:ro,noexec,size=1m",
    "--mount", shared + ",readonly",
    "-e", "STORAGE_PREVIEW_MODE=socket",
    "--memory",
    "256m",
    "-p",
    "127.0.0.1::8082",
    "--mount",
    `type=bind,source=${fixtureDir},target=/fixtures,readonly`,
    "-e",
    "STORAGE_CONFIG_FILE=/fixtures/config.json",
    "-e",
    `STORAGE_SIGNING_KEY=${signing}`,
    "-e",
    `DATABASE_URL=postgres://spark_test:${password}@qa-postgres:5432/spark_test?sslmode=disable`,
    "-e",
    "GOMEMLIMIT=180MiB",
    `spark-control-center-object-storage:${version}`,
  ];
  let plugin = run(...storageArgs);
  let pluginPort = port(plugin, 8082);
  await wait(
    async () => (await fetch(`http://127.0.0.1:${pluginPort}/readyz`)).ok,
  );
  // Fixture setup only: create a bucket using MinIO's in-container mc helper.
  docker(
    "exec",
    minio,
    "mc",
    "alias",
    "set",
    "qa",
    "http://127.0.0.1:9000",
    "storage-test",
    password,
  );
  docker("exec", minio, "mc", "mb", "qa/spark-artifacts");
  docker("exec", minio, "mc", "mb", "qa/secondary-artifacts");
  const nginx = `server {listen 8080;root /usr/share/nginx/html;location / {try_files $uri /index.html;}location /api/ {proxy_pass http://qa-core:8081/;proxy_http_version 1.1;proxy_request_buffering off;proxy_buffering off;client_max_body_size 17m;proxy_set_header Host $http_host;proxy_read_timeout 600s;}}
 `;
  await writeFile(resolve(fixtureDir, "nginx.conf"), nginx);
  const frontend = run(
    "--name",
    `${prefix}-web`,
    "--network",
    network,
    "-p",
    "127.0.0.1::8080",
    "--mount",
    `type=bind,source=${resolve(fixtureDir, "nginx.conf")},target=/etc/nginx/conf.d/default.conf,readonly`,
    `spark-control-center:${version}`,
  );
  origin = `http://127.0.0.1:${port(frontend, 8080)}`;
  await wait(async () => (await fetch(`${origin}/login`)).ok);
  const login = await fetch(`${origin}/api/v1/auth/login`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username: "qa-admin", password }),
  });
  assert.equal(login.status, 200);
  cookie = login.headers.get("set-cookie").split(";")[0];
  const admin = await login.json();
  const logApp = await api(
    "/namespaces/spark/applications",
    "POST",
    JSON.stringify({
      yaml: "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: logs-regression\n  namespace: spark\nspec:\n  type: Scala\n  mode: cluster\n  image: spark:3.5.3\n  mainClass: org.apache.spark.examples.SparkPi\n  mainApplicationFile: local:///opt/spark/examples/jars/spark-examples.jar\n  sparkVersion: 3.5.3\n  driver:\n    cores: 1\n    memory: 1g\n    serviceAccount: spark\n  executor:\n    cores: 1\n    instances: 1\n    memory: 1g\n",
    }),
  );
  const driverLogPath =
    "/namespaces/spark/applications/logs-regression/driver/logs";
  const earlyLogs = await api(
    `${driverLogPath}?mode=range&startLine=1&endLine=2000`,
  );
  assert.equal(earlyLogs.startLine, 1);
  assert(earlyLogs.lines[0].endsWith("driver-line-00001"));
  assert.equal(earlyLogs.hasMore, true);
  const middleLogs = await api(
    `${driverLogPath}?mode=range&startLine=6001&endLine=8000`,
  );
  assert(middleLogs.lines[0].endsWith("driver-line-06001"));
  const tailLogs = await api(`${driverLogPath}?mode=tail&limit=2000`);
  assert(tailLogs.lines[0].endsWith("driver-line-10051"));
  // Exercise persistent history via the full gateway, backend and SQL stack.
  await api(
    `/namespaces/spark/applications/${logApp.id}/kill`,
    "POST",
    JSON.stringify({ reason: "archive regression" }),
  );
  await api(
    `/namespaces/spark/applications/${logApp.id}`,
    "DELETE",
    JSON.stringify({ reason: "same-name replacement regression" }),
  );
  const replacement = await api(
    "/namespaces/spark/applications",
    "POST",
    JSON.stringify({
      yaml:
        logApp.yaml ||
        "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: logs-regression\n  namespace: spark\nspec:\n  type: Scala\n  mode: cluster\n  image: spark:3.5.3\n  mainClass: example.Main\n  mainApplicationFile: local:///app.jar\n  sparkVersion: 3.5.3\n",
    }),
  );
  assert.notEqual(replacement.id, logApp.id);
  const archive = await api(`/namespaces/spark/applications/${logApp.id}`);
  assert.equal(archive.historical, true);
  assert.equal(archive.state, "FAILED");
  assert.equal(
    (await api(`/namespaces/spark/applications/${replacement.id}`)).state,
    "RUNNING",
  );
  for (const suffix of ["/kill", ""]) {
    const blocked = await fetch(
      `${origin}/api/v1/namespaces/spark/applications/${logApp.id}${suffix}`,
      {
        method: suffix ? "POST" : "DELETE",
        headers: { Cookie: cookie, "Content-Type": "application/json" },
        body: "{}",
      },
    );
    assert.equal(blocked.status, 409, "archived action reached replacement");
  }
  await wait(async () => {
    const list = await api("/applications?page=1&pageSize=20");
    return (
      list.items.some((x) => x.id === logApp.id && x.historical) &&
      list.items.some((x) => x.id === replacement.id && !x.historical)
    );
  });
  const overview = await api("/dashboard/summary");
  assert.deepEqual(overview.capacity, { cpu: 8, memoryGiB: 32 });
  assert(overview.resourcePools.fixed.requested.cpu > 0);
  assert.deepEqual(overview.resourcePools.elastic, {
    requested: { cpu: 0, memoryGiB: 0 },
    used: { cpu: 0, memoryGiB: 0 },
    metricsAvailable: true,
  });
  const purge = await api(
    `/namespaces/spark/applications/${logApp.id}/history`,
    "DELETE",
    JSON.stringify({ reason: "archive cleanup regression" }),
  );
  assert.equal(purge.operation, "PURGE_HISTORY");
  const afterPurge = await api("/applications?page=1&pageSize=20");
  assert(!afterPurge.items.some((x) => x.id === logApp.id));
  assert(afterPurge.items.some((x) => x.id === replacement.id && !x.historical));
  let info = await api("/object-storage/connections");
  assert.deepEqual(info.connections[0].roots.map((x) => x.bucket).sort(), [
    "secondary-artifacts",
    "spark-artifacts",
  ]);
  const minimalUser = await api(
    "/users",
    "POST",
    JSON.stringify({
      username: "qa-minimal",
      password,
      role: "viewer",
      displayName: "Minimal viewer",
    }),
  );
  assert.equal(minimalUser.tenantId, "viewer");
  const minimalLogin = await fetch(`${origin}/api/v1/auth/login`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username: "qa-minimal", password }),
  });
  const minimalCookie = minimalLogin.headers.get("set-cookie").split(";")[0];
  const minimalSession = await (
    await fetch(`${origin}/api/v1/auth/me`, {
      headers: { Cookie: minimalCookie },
    })
  ).json();
  assert.equal(minimalSession.permissions.objectStorage, false);
  assert.equal(minimalSession.permissions.workflowsRead, false);
  for (const path of [
    "/object-storage/connections",
    "/templates",
    "/alerts",
    "/projects",
    "/diagnostics/fingerprints",
  ]) {
    assert.equal(
      (
        await fetch(`${origin}/api/v1${path}`, {
          headers: { Cookie: minimalCookie },
        })
      ).status,
      403,
      `minimum tenant allowed ${path}`,
    );
  }
  assert.equal(info.connections[0].roots[0].prefix, "team/a/");
  const invalidKey = "team/a/invalid.parquet";
  execFileSync("docker", ["exec", "-i", minio, "mc", "pipe", "qa/spark-artifacts/" + invalidKey], {input: "invalid"});
  await assert.rejects(api("/object-storage/preview" + obj(invalidKey)), /preview_invalid_file/);
  // A malformed object must not poison the resident decoder for the next user.
  assert.equal(JSON.parse(docker("inspect", decoder))[0].RestartCount, 0);
  // Both objects exceed pipe capacity and must reach the decoder intact.
  for (const fmt of ["avro", "parquet"]) {
    const file = execFileSync("docker", [
      "run", "--rm", "--network=none", "--entrypoint", "python",
      "spark-control-center-object-storage:" + version, "-c", `
import io, random, sys
rng = random.Random(42)
buf = io.BytesIO()
rows = [{"k": i, "v": rng.randbytes(340)} for i in range(7001)]
if sys.argv[1] == "avro":
    import fastavro
    fastavro.writer(buf, {"type":"record","name":"demo","fields":[
        {"name":"k","type":"long"}, {"name":"v","type":"bytes"}]}, rows)
else:
    import pyarrow as pa, pyarrow.parquet as pq
    pq.write_table(pa.Table.from_pylist(rows), buf, compression="zstd")
sys.stdout.buffer.write(buf.getvalue())
`, fmt,
    ], { maxBuffer: 4 << 20 });
    assert(file.length > 2 << 20);
    const key = "team/a/search." + fmt;
    execFileSync("docker", ["exec", "-i", minio, "mc", "pipe", "qa/spark-artifacts/" + key], {input: file});
    const scanUrl = "/object-storage/preview" + obj(key);
    const sample = await api(scanUrl);
    assert.equal(sample.rows.length, 50);
    const find = {version: sample.version, keys: ["7000", "40404"], column: 0, exact: true};
    const found = await api(scanUrl, "POST", JSON.stringify(find));
    assert.equal(found.complete, true);
    assert.deepEqual(found.counts, [1,0]);
    assert.equal(found.scanned, 7001);
    assert.deepEqual(found.rows.map(row => row[0]), ["7000"]);
    assert.deepEqual(found.hits, [{row:7001, column:"k"}]);
    await assert.rejects(api(scanUrl, "POST", JSON.stringify({...find, version:"stale"})), /409/);
    await assert.rejects(api(scanUrl, "POST", JSON.stringify({...find, keys:[""]})), /400/);
    await assert.rejects(api("/object-storage/preview" + obj("team/b/search." + fmt), "POST", JSON.stringify(find)), /403/);
    console.log("PASS: full-file " + fmt + " search through backend and MinIO, version check and ACL");
  }
  const first = await api(
    `/object-storage/uploads${obj("team/a/config.yaml")}`,
    "POST",
    JSON.stringify({ size: 7 }),
  );
  await api(
    "/object-storage/uploads/part?offset=0",
    "PUT",
    Buffer.from("initial"),
    { "X-Storage-Upload": first.ticket },
  );
  const created = await api(
    "/object-storage/uploads/complete",
    "POST",
    undefined,
    { "X-Storage-Upload": first.ticket },
  );
  const read = await api(`/object-storage/text${obj("team/a/config.yaml")}`);
  assert.equal(read.content, "initial");
  const edited = await api(
    `/object-storage/text${obj("team/a/config.yaml")}`,
    "PUT",
    JSON.stringify({ content: "updated", version: created.version }),
  );
  const conflict = await fetch(
    `${origin}/api/v1/object-storage/text${obj("team/a/config.yaml")}`,
    {
      method: "PUT",
      headers: { Cookie: cookie, "Content-Type": "application/json" },
      body: JSON.stringify({ content: "stale", version: created.version }),
    },
  );
  assert.equal(conflict.status, 409);
  const copied = await api(
    `/object-storage/copy${obj("team/a/config.yaml")}`,
    "POST",
    JSON.stringify({
      bucket: "spark-artifacts",
      key: "team/a/copied.yaml",
      version: edited.version,
    }),
  );
  const download = await fetch(
    `${origin}/api/v1/object-storage/download${obj("team/a/copied.yaml")}`,
    { headers: { Cookie: cookie } },
  );
  assert.equal(await download.text(), "updated");
  assert(download.headers.get("content-disposition").startsWith("attachment"));
  await api(
    `/object-storage/text${obj("team/a/nested/search-target.txt")}`,
    "POST",
    JSON.stringify({ content: "nested search", version: "" }),
  );
  const storageSearch = await api(
    `/object-storage/objects${obj("team/a/nested/")}&search=SEARCH-TARGET&limit=1`,
  );
  assert.deepEqual(
    (await api(`/object-storage/objects${obj("team/a/")}&search=SEARCH-TARGET`))
      .objects,
    [],
    "parent search expanded a child prefix",
  );
  let searchPage = storageSearch;
  const matchedKeys = searchPage.objects.map((x) => x.key);
  for (let batches = 0; searchPage.next; batches++) {
    assert(batches < 20, "search cursor failed to progress");
    searchPage = await api(
      `/object-storage/objects${obj("team/a/nested/")}&search=SEARCH-TARGET&limit=1&cursor=${encodeURIComponent(searchPage.next)}`,
    );
    matchedKeys.push(...searchPage.objects.map((x) => x.key));
  }
  assert.deepEqual(matchedKeys, ["team/a/nested/search-target.txt"]);
  const directory = await api(
    `/object-storage/objects${obj("team/a/")}&page=1&limit=10&sort=name&direction=desc`,
  );
  assert.equal(directory.total, directory.objects.length);
  assert(directory.objects.some((x) => x.directory && x.key === "team/a/nested/"));
  const names = directory.objects.map((x) => x.key);
  assert.deepEqual(names, [...names].sort().reverse());
  const filtered = await api(
    `/object-storage/objects${obj("team/a/")}&page=1&limit=10&search=SEARCH-TARGET`,
  );
  assert.equal(filtered.total, 0);
  const hugeSize = 40 << 20;
  const huge = await api(
    `/object-storage/uploads${obj("team/a/large.txt")}`,
    "POST",
    JSON.stringify({ size: hugeSize }),
  );
  await api(
    "/object-storage/uploads/part?offset=0",
    "PUT",
    Buffer.alloc(8 << 20, 120),
    { "X-Storage-Upload": huge.ticket },
  );
  remove(plugin);
  plugin = run(...storageArgs);
  pluginPort = port(plugin, 8082);
  await wait(
    async () => (await fetch(`http://127.0.0.1:${pluginPort}/readyz`)).ok,
  );
  const status = await api("/object-storage/uploads", "GET", undefined, {
    "X-Storage-Upload": huge.ticket,
  });
  assert.equal(status.offset, 8 << 20);
  for (let offset = 8 << 20; offset < hugeSize; offset += 8 << 20)
    await api(
      `/object-storage/uploads/part?offset=${offset}`,
      "PUT",
      Buffer.alloc(8 << 20, 120),
      { "X-Storage-Upload": huge.ticket },
    );
  await api("/object-storage/uploads/complete", "POST", undefined, {
    "X-Storage-Upload": huge.ticket,
  });
  const preview = await fetch(
    `${origin}/api/v1/object-storage/text${obj("team/a/large.txt")}`,
    { headers: { Cookie: cookie } },
  );
  assert.equal(preview.status, 200);
  const previewText = await preview.json();
  assert.equal(previewText.truncated, true);
  assert.equal(previewText.readOnly, true);
  assert(Buffer.byteLength(previewText.content) <= 1048576);
  const largeSave = await fetch(
    `${origin}/api/v1/object-storage/text${obj("team/a/large.txt")}`,
    {
      method: "PUT",
      headers: {
        Cookie: cookie,
        "Content-Type": "application/json",
        Origin: origin,
      },
      body: JSON.stringify({
        content: "must not overwrite truncated object",
        version: previewText.object.version,
      }),
    },
  );
  assert.equal(largeSave.status, 413);
  const largeDownload = await fetch(
    `${origin}/api/v1/object-storage/download${obj("team/a/large.txt")}`,
    { headers: { Cookie: cookie } },
  );
  let total = 0;
  for await (const chunk of largeDownload.body) total += chunk.length;
  assert.equal(total, hugeSize);
  const usage = JSON.parse(
    docker("stats", "--no-stream", "--format", "{{json .}}", plugin),
  );
  console.log(
    `Storage memory snapshot under 256MiB container limit: ${usage.MemUsage}`,
  );
  // Four transfers exercise the configured slot limit without whole-file buffers.
  let sampling = true;
  const samples = [];
  const monitor = (async () => {
    while (sampling) {
      const result = await dockerAsync("docker", [
        "stats",
        "--no-stream",
        "--format",
        "{{json .}}",
        plugin,
      ]);
      samples.push(JSON.parse(result.stdout.trim()).MemUsage);
      await sleep(250);
    }
  })();
  try {
    const uploads = await Promise.all(
      Array.from({ length: 4 }, (_, i) =>
        api(
          `/object-storage/uploads${obj(`team/a/concurrent-${i}.bin`)}`,
          "POST",
          JSON.stringify({ size: hugeSize }),
        ),
      ),
    );
    for (let offset = 0; offset < hugeSize; offset += 8 << 20) {
      await Promise.all(
        uploads.map((u) =>
          api(
            `/object-storage/uploads/part?offset=${offset}`,
            "PUT",
            Buffer.alloc(8 << 20, 120),
            { "X-Storage-Upload": u.ticket },
          ),
        ),
      );
    }
    await Promise.all(
      uploads.map((u) =>
        api("/object-storage/uploads/complete", "POST", undefined, {
          "X-Storage-Upload": u.ticket,
        }),
      ),
    );
    await Promise.all(
      Array.from({ length: 4 }, async (_, i) => {
        const response = await fetch(
          `${origin}/api/v1/object-storage/download${obj(`team/a/concurrent-${i}.bin`)}`,
          { headers: { Cookie: cookie } },
        );
        assert.equal(response.status, 200);
        let bytes = 0;
        for await (const chunk of response.body) bytes += chunk.length;
        assert.equal(bytes, hugeSize);
      }),
    );
  } finally {
    sampling = false;
    await monitor;
  }
  const memoryMiB = (value) => {
    const match = value.match(/^([\d.]+)([KMGT]?)iB/);
    assert(match, `Unknown memory unit: ${value}`);
    return (
      Number(match[1]) *
      { "": 1 / 1048576, K: 1 / 1024, M: 1, G: 1024, T: 1048576 }[match[2]]
    );
  };
  assert(samples.length);
  assert(Math.max(...samples.map(memoryMiB)) < 256);
  assert.equal(JSON.parse(docker("inspect", plugin))[0].State.OOMKilled, false);
  console.log(
    `Maximum sampled memory during four concurrent 40MiB uploads/downloads: ${Math.max(...samples.map(memoryMiB)).toFixed(2)} MiB (256 MiB container limit).`,
  );
  const forbidden = await fetch(
    `${origin}/api/v1/object-storage/objects${obj("team/ab/")}`,
    { headers: { Cookie: cookie, "X-Spark-Storage-Identity": "forged" } },
  );
  assert.equal(forbidden.status, 403);
  const direct = await fetch(`http://127.0.0.1:${pluginPort}/v1/connections`, {
    headers: { "X-Spark-Storage-Identity": "forged" },
  });
  assert.equal(direct.status, 401);
  const viewer = await api(
    "/users",
    "POST",
    JSON.stringify({
      username: "qa-viewer",
      password,
      role: "viewer",
      displayName: "Viewer",
      tenantId: "viewer",
    }),
  );
  const disabledPolicies = await api("/object-storage/policies");
  assert.equal(
    disabledPolicies.users.find((u) => u.id === viewer.id).storageEnabled,
    false,
  );
  await api(
    "/tenants/viewer",
    "PATCH",
    JSON.stringify({
      name: "Viewer storage users",
      permissions: { allNamespaces: true, objectStorage: true },
    }),
  );
  const availablePolicies = await api("/object-storage/policies");
  const target = availablePolicies.users.find((u) => u.id === viewer.id);
  assert.equal(target.tenantId, "viewer");
  assert.equal(target.tenantName, "Viewer storage users");
  assert.equal(target.storageEnabled, true);
  await api(
    "/object-storage/policies",
    "POST",
    JSON.stringify({
      grant: {
        userId: viewer.id,
        tenantId: "admin", // Must resolve the target identity rather than trust this field.
        connection: "minio",
        bucket: "spark-artifacts",
        prefix: "team/a/",
        actions: ["list", "read", "download"],
      },
      confirmRoot: false,
    }),
  );
  const savedPolicy = (await api("/object-storage/policies")).grants.find(
    (g) => g.userId === viewer.id,
  );
  assert.equal(savedPolicy.tenantId, "viewer");
  await api(
    `/users/${viewer.id}`,
    "PATCH",
    JSON.stringify({ tenantId: "default" }),
  );
  const tenantAudit = (await api("/audit")).find(
    (a) =>
      a.applicationName === "qa-viewer" && a.operation === "USER_TENANT_CHANGE",
  );
  assert(tenantAudit);
  assert.equal(tenantAudit.operator, "qa-admin");
  assert(tenantAudit.message.includes("Viewer storage users (viewer) ->"));
  assert(tenantAudit.message.includes("(default)"));
  assert(!tenantAudit.message.includes(password));
  await api(
    `/users/${viewer.id}`,
    "PATCH",
    JSON.stringify({ tenantId: "viewer" }),
  );
  const viewerLogin = await fetch(`${origin}/api/v1/auth/login`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username: "qa-viewer", password }),
  });
  const viewerCookie = viewerLogin.headers.get("set-cookie").split(";")[0];
  const readOnly = await fetch(
    `${origin}/api/v1/object-storage/objects${obj("team/a/config.yaml")}&version=${edited.version}`,
    { method: "DELETE", headers: { Cookie: viewerCookie } },
  );
  assert.equal(readOnly.status, 403);
  const records = await api("/object-storage/operations");
  assert.equal(records.filter((x) => x.action === "UPLOAD").length, 6);
  assert.equal(records.filter((x) => x.action === "DOWNLOAD").length, 6);
  const viewerDownload = await fetch(
    `${origin}/api/v1/object-storage/download${obj("team/a/config.yaml")}`,
    { headers: { Cookie: viewerCookie } },
  );
  assert.equal(viewerDownload.status, 200);
  assert((await viewerDownload.arrayBuffer()).byteLength > 0);
  await wait(async () => (await api("/object-storage/operations")).some(
    (entry) => entry.user === "qa-viewer" && entry.tenantId === "viewer" &&
      entry.key === "team/a/config.yaml" && entry.action === "DOWNLOAD" && entry.result === "succeeded",
  ));
  await api(
    "/object-storage/policies",
    "POST",
    JSON.stringify({
      grant: {
        userId: viewer.id,
        connection: "minio",
        bucket: "spark-artifacts",
        prefix: "team/a/",
        actions: ["list", "read", "download", "upload", "edit"],
      },
      confirmRoot: false,
    }),
  );
  const viewerText = async (method, content, version = "") =>
    fetch(
      `${origin}/api/v1/object-storage/text${obj("team/a/viewer-created.json")}`,
      {
        method,
        headers: {
          Cookie: viewerCookie,
          "Content-Type": "application/json",
          Origin: origin,
        },
        body: JSON.stringify({ content, version }),
      },
    );
  const createdResponse = await viewerText("POST", '{"value":1}');
  assert.equal(createdResponse.status, 200);
  const createdText = await createdResponse.json();
  assert.equal((await viewerText("POST", "{}")).status, 409);
  assert.equal(
    (await viewerText("PUT", '{"value":2}', createdText.version)).status,
    200,
  );
  const viewerPolicy = await fetch(`${origin}/api/v1/object-storage/policies`, {
    method: "POST",
    headers: {
      Cookie: viewerCookie,
      "Content-Type": "application/json",
      Origin: origin,
    },
    body: "{}",
  });
  assert.equal(viewerPolicy.status, 403);
  const createdRead = await api(
    `/object-storage/text${obj("team/a/viewer-created.json")}`,
  );
  assert.equal(createdRead.content, '{"value":2}');
  await api(
    "/object-storage/policies",
    "POST",
    JSON.stringify({
      grant: {
        userId: viewer.id,
        connection: "minio",
        bucket: "spark-artifacts",
        prefix: "team/a/",
        actions: ["list", "read", "download"],
      },
      confirmRoot: false,
    }),
  );
  assert.equal(
    (await viewerText("PUT", "{}", createdRead.object.version)).status,
    403,
  );
  if (process.env.QA_STORAGE_VISUAL === "1") {
    const instances = await dockerAsync(
      process.execPath,
      [resolve("scripts/visual-qa-application-instances.mjs")],
      {
        env: { ...process.env, QA_BASE_URL: origin, QA_CORE_COOKIE: cookie },
        timeout: 120000,
      },
    );
    console.log(instances.stdout.trim());
    const { stdout } = await dockerAsync(
      process.execPath,
      [resolve("scripts/visual-qa-object-storage.mjs")],
      {
        env: { ...process.env, QA_BASE_URL: origin },
        timeout: 240000,
      },
    );
    console.log(stdout.trim());
    const tenantVisual = await dockerAsync(
      process.execPath,
      [resolve("scripts/visual-qa-tenant-permissions.mjs")],
      { env: { ...process.env, QA_BASE_URL: origin }, timeout: 240000 },
    );
    console.log(tenantVisual.stdout.trim());
    const auditVisual = await dockerAsync(
      process.execPath,
      [resolve("scripts/visual-qa-user-audit.mjs")],
      {
        env: { ...process.env, QA_BASE_URL: origin, QA_CORE_COOKIE: cookie },
        timeout: 120000,
      },
    );
    console.log(auditVisual.stdout.trim());
    const logVisual = await dockerAsync(
      process.execPath,
      [resolve("scripts/visual-qa-driver-logs.mjs")],
      {
        env: { ...process.env, QA_BASE_URL: origin, QA_CORE_COOKIE: cookie },
        timeout: 120000,
      },
    );
    console.log(logVisual.stdout.trim());
  }
  await api(
    `/object-storage/objects${obj("team/a/copied.yaml")}&version=${copied.version}`,
    "DELETE",
  );
  remove(plugin);
  assert.equal(
    (await fetch(`http://127.0.0.1:${corePort}/readyz`)).status,
    200,
  );
  assert.equal(
    (
      await fetch(`${origin}/api/v1/object-storage/connections`, {
        headers: { Cookie: cookie },
      })
    ).status,
    503,
  );
  assert.equal(
    (
      await fetch(`${origin}/api/v1/applications`, {
        headers: { Cookie: cookie },
      })
    ).status,
    200,
  );
  console.log(
    "PASS: three production images, core login/session, same-origin streaming, real MinIO upload/edit/copy/download/delete, 40MiB transfer, plugin replacement recovery, viewer/prefix enforcement and compact audits.",
  );
} catch (error) {
  for (const id of containers) {
    try {
      const meta = JSON.parse(docker("inspect", id))[0];
      if (meta.State.ExitCode !== 0 || meta.State.Status === "exited")
        console.error(docker("logs", "--tail", "8", id));
    } catch {}
  }
  throw error;
} finally {
  clearInterval(keepAlive);
  for (const id of [...containers].reverse()) remove(id);
  if (socketVolume) docker("volume", "rm", socketVolume);
  if (network) docker("network", "rm", network);
  // Fixture credentials are ephemeral. Leave only non-sensitive result artifacts.
  const { rm } = await import("node:fs/promises");
  const folder = resolve(".qa", prefix);
  assert(
    folder.startsWith(resolve(".qa") + "\\") ||
      folder.startsWith(resolve(".qa") + "/"),
  );
  await rm(folder, { recursive: true, force: true });
}
