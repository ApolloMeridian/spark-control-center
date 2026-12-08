package org.sparkconsole;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Proxy;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.StringJoiner;
import java.util.Set;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.apache.iceberg.BaseMetadataTable;
import org.apache.iceberg.BaseTable;
import org.apache.iceberg.spark.SparkCachedTableCatalog;
import org.apache.iceberg.spark.SparkTableCache;
import org.apache.iceberg.spark.source.SparkTable;
import org.apache.iceberg.spark.source.StagedSparkTable;
import org.apache.spark.sql.SparkSession;
import org.apache.spark.sql.SparkSessionExtensions;
import org.apache.spark.sql.SparkSessionExtensionsProvider;
import org.apache.spark.sql.catalyst.analysis.ResolvedIdentifier;
import org.apache.spark.sql.catalyst.analysis.ResolvedNamespace;
import org.apache.spark.sql.catalyst.analysis.ResolvedTable;
import org.apache.spark.sql.catalyst.analysis.UnresolvedTable;
import org.apache.spark.sql.catalyst.parser.ParserInterface;
import org.apache.spark.sql.catalyst.plans.logical.CallStatement;
import org.apache.spark.sql.execution.command.ResetCommand;
import org.apache.spark.sql.execution.command.SetCommand;
import org.apache.spark.sql.catalyst.plans.logical.InsertIntoStatement;
import org.apache.spark.sql.catalyst.plans.logical.UpdateTable;
import org.apache.spark.sql.catalyst.plans.logical.DeleteFromTable;
import org.apache.spark.sql.catalyst.plans.logical.LogicalPlan;
import org.apache.spark.sql.catalyst.plans.logical.MergeIntoTable;
import org.apache.spark.sql.catalyst.plans.logical.RenameTable;
import org.apache.spark.sql.catalyst.plans.logical.SetTableProperties;
import org.apache.spark.sql.catalyst.plans.logical.TruncateTable;
import org.apache.spark.sql.catalyst.plans.logical.UnsetTableProperties;
import org.apache.spark.sql.catalyst.plans.logical.UnresolvedWith;
import org.apache.spark.sql.catalyst.plans.logical.V2WriteCommand;
import org.apache.spark.sql.connector.catalog.CatalogPlugin;
import org.apache.spark.sql.connector.catalog.Identifier;
import org.apache.spark.sql.execution.datasources.v2.DataSourceV2Relation;
import org.apache.spark.sql.execution.datasources.LogicalRelation;
import org.apache.spark.sql.catalyst.catalog.HiveTableRelation;
import scala.runtime.AbstractFunction1;
import scala.runtime.AbstractFunction2;
import scala.runtime.BoxedUnit;

/** Installed only in the console's dedicated Spark SQL engine. */
public final class DriverGuard implements SparkSessionExtensionsProvider {
    private static final String READY = "SELECT spark_console_guard_version()";
    private static final String HANDSHAKE = "SELECT spark_console_guard_handshake()";
    private static final String VERSION = "spark-console-driver-v6";
    private static final String INSTALL = "SET " + DriverPolicy.TICKET + "=";
    private static final Set<String> COMPACTION_READ_OPTIONS = Set.of("path", "scan-task-set-id", "split-size", "file-open-cost");
    private static final Set<String> COMPACTION_WRITE_OPTIONS = Set.of("path", "rewritten-file-scan-task-set-id",
            "target-file-size-bytes", "target-delete-file-size-bytes", "distribution-mode", "output-spec-id");
    // Keep this ordered contract in sync with verifyDriver in the gateway.
    private static final String[] HANDSHAKE_SETTINGS = {
            DriverPolicy.SESSION, "$catalog", "$catalog.catalog-impl",
            "$catalog.console-principal-id", "$catalog.scope",
            "$catalog.uri", "$catalog.warehouse",
            "$catalog.cache-enabled", "spark.sql.defaultCatalog",
            "$catalog.header.Polaris-Realm", "spark.sql.variable.substitute",
            "spark.sql.iceberg.merge-schema", "spark.sql.sources.partitionOverwriteMode",
            "spark.sql.thriftServer.incrementalCollect"
    };

    @Override
    public BoxedUnit apply(SparkSessionExtensions extensions) {
        extensions.injectParser(new AbstractFunction2<SparkSession, ParserInterface, ParserInterface>() {
            @Override
            public ParserInterface apply(SparkSession session, ParserInterface delegate) {
                return (ParserInterface) Proxy.newProxyInstance(ParserInterface.class.getClassLoader(),
                        new Class<?>[]{ParserInterface.class}, (proxy, method, args) -> {
                            if (method.getName().equals("parsePlan")) {
                                String statement = (String)args[0];
                                if (statement.equals(READY)) return delegate.parsePlan("SELECT '" + VERSION + "' AS version");
                                if (statement.equals(HANDSHAKE)) {
                                    return delegate.parsePlan("SELECT '" + handshake(session) + "' AS handshake");
                                }
                                if (statement.startsWith(INSTALL)) {
                                    DriverPolicy.install(session, statement.substring(INSTALL.length()));
                                    return delegate.parsePlan("SELECT 1");
                                }
                                if (trustedProbe(statement)) return delegate.parsePlan(statement);
                                var policy = DriverPolicy.forSession(session);
                                if (!policy.accepts(statement)) throw DriverPolicy.denied();
                                var parsed = delegate.parsePlan(statement);
                                if (parsed instanceof CallStatement) {
                                    if (!SqlGuard.procedureBinding((CallStatement)parsed, DriverPolicy.catalogName(session)).equals(policy.procedure())) throw DriverPolicy.denied();
                                } else if (!policy.procedure().equals("-")) {
                                    throw DriverPolicy.denied();
                                }
                                if (parsed instanceof SetCommand || parsed instanceof ResetCommand) SqlGuard.sessionSetting(parsed);
                                var executable = parsed;
                                while (executable instanceof UnresolvedWith) executable = ((UnresolvedWith)executable).child();
                                if (executable instanceof InsertIntoStatement) {
                                    var insert = (InsertIntoStatement)executable;
                                    SqlGuard.checkInsert(insert);
                                    if (insert.overwrite() && !"dynamic".equalsIgnoreCase(session.conf().get("spark.sql.sources.partitionOverwriteMode", "static"))) {
                                        throw new IllegalArgumentException("Console SQL requires dynamic partition overwrite mode.");
                                    }
                                }
                                if ((executable instanceof MergeIntoTable || executable instanceof InsertIntoStatement) &&
                                        !"false".equalsIgnoreCase(session.conf().get("spark.sql.iceberg.merge-schema", "false"))) {
                                    throw new IllegalArgumentException("Implicit Iceberg schema evolution is disabled for console SQL.");
                                }
                                if ((executable instanceof InsertIntoStatement || executable instanceof MergeIntoTable ||
                                        executable instanceof UpdateTable || executable instanceof DeleteFromTable) &&
                                        !session.conf().get("spark.wap.branch", "").isBlank() && !policy.allowsWapWrite()) {
                                    throw new IllegalArgumentException("Writing with spark.wap.branch requires branchWrite permission.");
                                }
                                if (parsed instanceof SetTableProperties) {
                                    var properties = ((SetTableProperties)parsed).properties();
                                    SqlGuard.tablePropertiesAreRetentionManaged(properties.keysIterator(), properties, false);
                                } else if (parsed instanceof UnsetTableProperties) {
                                    SqlGuard.tablePropertiesAreRetentionManaged(((UnsetTableProperties)parsed).propertyKeys().iterator(), null, false);
                                }
                                if (parsed instanceof TruncateTable) {
                                    var table = ((TruncateTable)parsed).table();
                                    if (!(table instanceof UnresolvedTable)) throw DriverPolicy.denied();
                                    var parts = ((UnresolvedTable)table).multipartIdentifier().iterator();
                                    var name = new StringJoiner(".");
                                    while (parts.hasNext()) {
                                        var part = SqlGuard.identifier(parts.next());
                                        name.add("`" + part + "`");
                                    }
                                    return delegate.parsePlan("DELETE FROM " + name);
                                }
                                if (parsed instanceof RenameTable) {
                                    var rename = (RenameTable)parsed;
                                    // Spark treats every destination segment before the table as a namespace.
                                    if (rename.newName().size() > 2 && rename.newName().head().equalsIgnoreCase(DriverPolicy.catalogName(session))) {
                                        return rename.copy(rename.child(), (scala.collection.Seq<String>)rename.newName().drop(1), rename.isView());
                                    }
                                }
                                return parsed;
                            }
                            try {
                                return method.invoke(delegate, args);
                            } catch (InvocationTargetException failure) {
                                throw failure.getCause();
                            }
                        });
            }
        });
        extensions.injectCheckRule(new AbstractFunction1<SparkSession, scala.Function1<LogicalPlan, BoxedUnit>>() {
            @Override
            public scala.Function1<LogicalPlan, BoxedUnit> apply(SparkSession session) {
                return new AbstractFunction1<LogicalPlan, BoxedUnit>() {
                    @Override
                    public BoxedUnit apply(LogicalPlan plan) {
                        check(plan, session);
                        return BoxedUnit.UNIT;
                    }
                };
            }
        });
        return BoxedUnit.UNIT;
    }

    private static boolean trustedProbe(String sql) {
        return sql.equals("SELECT 1");
    }

    private static String handshake(SparkSession session) {
        try {
            var key = System.getenv("SPARK_CONSOLE_ENGINE_SIGNING_KEY");
            if (key == null || key.length() < 32) throw DriverPolicy.denied();
            var payload = new StringJoiner("\n").add(VERSION);
            var catalog = "spark.sql.catalog." + DriverPolicy.catalogName(session);
            for (var setting : HANDSHAKE_SETTINGS) {
                var value = session.conf().get(setting.replace("$catalog", catalog), "");
                if (value.isEmpty() || value.contains("\n")) throw DriverPolicy.denied();
                payload.add(value);
            }
            var mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            return Base64.getEncoder().encodeToString(mac.doFinal(payload.toString().getBytes(StandardCharsets.UTF_8)));
        } catch (Exception failure) {
            throw DriverPolicy.denied();
        }
    }

    private static void requireCatalog(CatalogPlugin catalog, SparkSession session) {
        if (!(catalog instanceof ManagedSparkCatalog) || !catalog.name().equals(DriverPolicy.catalogName(session))) {
            throw DriverPolicy.denied();
        }
    }

    private static void requireBinding(CatalogPlugin catalog, Identifier identifier, SparkSession session) {
        requireCatalog(catalog, session);
        String name = String.join(".", identifier.namespace()) + "." + identifier.name();
        var policy = DriverPolicy.forSession(session);
        if (policy.binding(name) == null && policy.binding("@branch:" + name) == null) throw DriverPolicy.denied();
    }

    private static void check(LogicalPlan plan, SparkSession session) {
        if (plan instanceof DataSourceV2Relation) {
            var relation = (DataSourceV2Relation) plan;
            if (relation.catalog().isDefined() && relation.identifier().isDefined() &&
                    SqlGuard.writeOptionsOnly(relation.options())) {
                var catalog = relation.catalog().get();
                var identifier = relation.identifier().get();
                requireCatalog(catalog, session);
                var name = String.join(".", identifier.namespace()) + "." + identifier.name();
                var policy = DriverPolicy.forSession(session);
                boolean authorizedStage = relation.table() instanceof StagedSparkTable &&
                        "00000000-0000-0000-0000-000000000000".equals(policy.binding("@create:" + name));
                if (!authorizedStage) requireBinding(catalog, identifier, session);
            } else if (!maintenanceRelation(relation, session)) {
                throw DriverPolicy.denied();
            }
        } else if (plan instanceof ResolvedTable) {
            var table = (ResolvedTable) plan;
            requireBinding(table.catalog(), table.identifier(), session);
        } else if (plan instanceof ResolvedIdentifier) {
            requireCatalog(((ResolvedIdentifier)plan).catalog(), session);
        } else if (plan instanceof ResolvedNamespace) {
            requireCatalog(((ResolvedNamespace)plan).catalog(), session);
        } else if (plan instanceof LogicalRelation || plan instanceof HiveTableRelation) {
            throw DriverPolicy.denied();
        }
        if (plan instanceof V2WriteCommand) check((LogicalPlan)((V2WriteCommand)plan).table(), session);
        var nested = plan.subqueries().iterator();
        while (nested.hasNext()) check(nested.next(), session);
        var children = plan.children().iterator();
        while (children.hasNext()) check(children.next(), session);
    }

    private static boolean maintenanceRelation(DataSourceV2Relation relation, SparkSession session) {
        if (!(relation.table() instanceof SparkTable)) return false;
        String expected;
        if (relation.catalog().isEmpty() && relation.identifier().isEmpty() && relation.options().isEmpty()) {
            // Maintenance metadata scans have no catalog identifier.
            expected = DriverPolicy.compactionBinding(session);
            if (expected == null) expected = DriverPolicy.forSession(session).binding("@maintenance");
        } else if (compactionRelation(relation)) {
            expected = DriverPolicy.compactionBinding(session);
        } else {
            return false;
        }
        var table = ((SparkTable)relation.table()).table();
        if (table instanceof BaseMetadataTable) table = ((BaseMetadataTable)table).table();
        return expected != null && table instanceof BaseTable &&
                expected.equals(((BaseTable)table).operations().current().uuid());
    }

    private static boolean compactionRelation(DataSourceV2Relation relation) {
        if (relation.catalog().isEmpty() || !(relation.catalog().get() instanceof SparkCachedTableCatalog)) return false;
        var options = relation.options();
        String task = options.get("scan-task-set-id");
        if (task != null && !COMPACTION_READ_OPTIONS.containsAll(options.keySet())) return false;
        if (task == null) {
            task = options.get("rewritten-file-scan-task-set-id");
            if (!COMPACTION_WRITE_OPTIONS.containsAll(options.keySet())) return false;
        }
        return task != null && task.matches("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}") &&
                task.equals(options.get("path")) &&
                SparkTableCache.get().get(task) == ((SparkTable)relation.table()).table();
    }
}
