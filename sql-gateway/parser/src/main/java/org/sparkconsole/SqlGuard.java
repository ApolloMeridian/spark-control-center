package org.sparkconsole;

import com.sun.net.httpserver.HttpServer;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.ZoneId;
import java.time.temporal.ChronoUnit;
import java.util.Base64;
import java.util.HashSet;
import java.util.ArrayList;
import java.util.List;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import org.antlr.v4.runtime.CharStreams;
import org.antlr.v4.runtime.Token;
import org.apache.spark.network.util.JavaUtils;
import org.apache.spark.sql.catalyst.analysis.UnresolvedFunction;
import org.apache.spark.sql.catalyst.analysis.UnresolvedRelation;
import org.apache.spark.sql.catalyst.analysis.UnresolvedIdentifier;
import org.apache.spark.sql.catalyst.analysis.UnresolvedNamespace;
import org.apache.spark.sql.catalyst.analysis.UnresolvedTable;
import org.apache.spark.sql.catalyst.analysis.UnresolvedTableOrView;
import org.apache.spark.sql.catalyst.analysis.UnresolvedTableValuedFunction;
import org.apache.spark.sql.catalyst.analysis.UnresolvedView;
import org.apache.spark.sql.catalyst.analysis.RelationTimeTravel;
import org.apache.spark.sql.catalyst.analysis.UnresolvedInlineTable;
import org.apache.spark.sql.catalyst.analysis.UnresolvedHaving;
import org.apache.spark.sql.catalyst.analysis.UnresolvedTVFAliases;
import org.apache.spark.sql.catalyst.analysis.UnresolvedSubqueryColumnAliases;
import org.apache.spark.sql.catalyst.analysis.FunctionRegistry;
import org.apache.spark.sql.catalyst.FunctionIdentifier;
import org.apache.spark.sql.catalyst.expressions.Expression;
import org.apache.spark.sql.catalyst.expressions.GroupingSets;
import org.apache.spark.sql.catalyst.expressions.Literal;
import org.apache.spark.sql.catalyst.expressions.SubqueryExpression;
import org.apache.spark.sql.catalyst.parser.ParseException;
import org.apache.spark.sql.catalyst.parser.SqlBaseLexer;
import org.apache.spark.sql.catalyst.parser.UpperCaseCharStream;
import org.apache.spark.sql.catalyst.parser.extensions.IcebergSparkSqlExtensionsParser;
import org.apache.spark.sql.catalyst.plans.logical.*;
import org.apache.spark.sql.execution.SparkSqlParser;
import org.apache.spark.sql.execution.command.ExplainCommand;
import org.apache.spark.sql.execution.command.CreateViewCommand;
import org.apache.spark.sql.execution.command.CreateTableLikeCommand;
import org.apache.spark.sql.execution.command.DescribeQueryCommand;
import org.apache.spark.sql.execution.command.ResetCommand;
import org.apache.spark.sql.execution.command.SetCommand;
import org.apache.spark.sql.internal.SQLConf;
import org.apache.spark.sql.types.StructType;
import org.apache.spark.sql.types.DataTypes;
import org.apache.spark.unsafe.types.UTF8String;
import org.apache.spark.sql.util.CaseInsensitiveStringMap;
import scala.collection.Seq;
import scala.collection.Iterator;

public final class SqlGuard {
    private final String catalog;
    private final String namespace;
    private final Set<String> tempViews;
    private final Set<String> historyTables = new TreeSet<>();
    private final Set<String> auditReferences = new TreeSet<>();
    private String operation = "";
    private String rewritten = "";
    private String relativeTimestampSQL = "";

    private SqlGuard(String catalog, String namespace, Set<String> tempViews) {
        if (!catalog.matches("[a-z_][a-z0-9_]{0,127}") || Set.of("global_temp", "spark_catalog", "system").contains(catalog)) {
            throw new UnsupportedOperationException("Invalid managed catalog");
        }
        this.catalog = catalog;
        this.namespace = namespace;
        this.tempViews = tempViews;
    }
    private static final Set<Class<? extends LogicalPlan>> PLANS = Set.of(
            Project.class, Filter.class, Aggregate.class, Sort.class, GlobalLimit.class, LocalLimit.class,
            Distinct.class, Join.class, Union.class, Intersect.class, Except.class, SubqueryAlias.class,
            UnresolvedRelation.class, UnresolvedWith.class, OneRowRelation.class, Window.class,
            RepartitionByExpression.class, Repartition.class, Offset.class, UnresolvedInlineTable.class,
            Generate.class, UnresolvedTableValuedFunction.class, Sample.class, UnresolvedHint.class, Pivot.class,
            Unpivot.class, WithWindowDefinition.class, UnresolvedSubqueryColumnAliases.class, Tail.class,
            UnresolvedHaving.class, Expand.class, LateralJoin.class, UnresolvedTVFAliases.class, Deduplicate.class);
    private static final Set<String> UNSAFE_FUNCTIONS = Set.of("reflect", "reflect2", "java_method",
            "raise_error", "assert_true", "input_file_name", "input_file_block_start", "input_file_block_length");
    private static final Set<String> TABLE_FUNCTIONS = Set.of("range", "explode", "explode_outer",
            "inline", "inline_outer", "posexplode", "posexplode_outer", "stack", "json_tuple");
    private static final Set<String> TABLE_PROPERTIES = Set.of("comment", "write.format.default",
            "write.distribution-mode", "write.target-file-size-bytes", "write.wap.enabled",
            "write.object-storage.enabled", "gc.enabled");
    private static final List<String> TABLE_PROPERTY_PREFIXES = List.of(
            "write.parquet.", "write.orc.", "write.avro.", "write.delete.", "write.update.",
            "write.merge.", "write.metadata.", "write.spark.", "read.", "commit.", "compatibility.", "metrics.");
    private static final Set<String> ICEBERG_FUNCTIONS = Set.of(
            "bucket", "truncate", "years", "months", "days", "hours", "year", "month", "day", "hour");
    private static final Set<String> RETENTION_PROPERTIES = Set.of(
            "history.expire.max-snapshot-age-ms", "history.expire.min-snapshots-to-keep",
            "history.expire.max-ref-age-ms");
    private static final Set<String> ICEBERG_METADATA_TABLES = Set.of(
            "entries", "files", "data_files", "delete_files", "history", "snapshots",
            "manifests", "partitions", "refs", "all_data_files", "all_delete_files",
            "all_files", "all_manifests", "all_entries", "position_deletes", "metadata_log_entries");

    static String identifier(String value) {
        if (!value.matches("[A-Za-z_][A-Za-z0-9_-]{0,127}")) {
            throw new UnsupportedOperationException("Unsupported identifier");
        }
        return value;
    }

    private void expression(Expression expression, Set<String> ctes, Set<String> tables) {
        if (expression instanceof UnresolvedFunction) {
            UnresolvedFunction function = (UnresolvedFunction) expression;
            var parts = function.nameParts();
            String name = parts.last().toLowerCase(Locale.ROOT);
            boolean builtin = parts.size() == 1 && FunctionRegistry.builtin().functionExists(new FunctionIdentifier(name));
            boolean iceberg = ICEBERG_FUNCTIONS.contains(name) && (
                    parts.size() == 2 && parts.apply(0).equalsIgnoreCase("system") ||
                    parts.size() == 3 && parts.apply(0).equalsIgnoreCase(catalog) && parts.apply(1).equalsIgnoreCase("system"));
            if (UNSAFE_FUNCTIONS.contains(name) || !(builtin || iceberg)) {
                throw new UnsupportedOperationException("Unsupported function");
            }
        }
        if (expression instanceof SubqueryExpression) {
            plan((LogicalPlan) ((SubqueryExpression) expression).plan(), ctes, tables);
        }
        // Catalyst stores the original GROUP BY list separately from the grouping alternatives.
        if (expression instanceof GroupingSets) {
            var grouping = ((GroupingSets) expression).userGivenGroupByExprs().iterator();
            while (grouping.hasNext()) expression(grouping.next(), ctes, tables);
        }
        Iterator<Expression> children = expression.children().iterator();
        while (children.hasNext()) expression(children.next(), ctes, tables);
    }

    private void plan(LogicalPlan plan, Set<String> ctes, Set<String> tables) {
        if (plan instanceof RelationTimeTravel) {
            var travel = (RelationTimeTravel)plan;
            if (!(travel.relation() instanceof UnresolvedRelation)) {
                throw new UnsupportedOperationException("Time travel requires a managed Iceberg table");
            }
            var relation = (UnresolvedRelation)travel.relation();
            var parts = relation.multipartIdentifier();
            if (!relation.options().isEmpty() ||
                    (parts.size() == 1 && (ctes.contains(alias(parts.head())) || tempViews.contains(alias(parts.head()))))) {
                throw new UnsupportedOperationException("Time travel requires a managed Iceberg table");
            }
            String table = resource(parts, false);
            if (travel.version().isDefined()) {
                var version = travel.version().get();
                if (!validReference(version)) {
                    throw new UnsupportedOperationException("Unsupported snapshot selector");
                }
                auditReference("version", version);
            } else if (travel.timestamp().isDefined() && travel.timestamp().get() instanceof Literal) {
                var cutoff = ((Literal)travel.timestamp().get()).value();
                if (cutoff == null) throw new UnsupportedOperationException("Use a literal time travel timestamp");
                auditReference("time", cutoff);
            } else {
                throw new UnsupportedOperationException("Use a literal time travel timestamp");
            }
            historyTables.add(table);
            tables.add(table);
            return;
        }
        if (!PLANS.contains(plan.getClass())) {
            throw new UnsupportedOperationException("Unsupported SQL operation");
        }
        if (plan instanceof UnresolvedWith) {
            UnresolvedWith with = (UnresolvedWith) plan;
            Set<String> aliases = new HashSet<>(ctes);
            var items = with.cteRelations().iterator();
            while (items.hasNext()) {
                var item = items.next();
                plan(item._2(), aliases, tables);
                aliases.add(alias(item._1()));
            }
            plan(with.child(), aliases, tables);
            return;
        }
        if (plan instanceof UnresolvedRelation) {
            UnresolvedRelation table = (UnresolvedRelation) plan;
            var parts = table.multipartIdentifier();
            if (parts.size() == 1 && ctes.contains(alias(parts.head()))) return;
            if (!table.options().isEmpty()) {
                throw new UnsupportedOperationException("Unsupported relation options");
            }
            tables.add(parts.size() == 1 && tempViews.contains(alias(parts.head()))
                    ? alias(parts.head()) : resource(parts, false, true, true));
        }
        if (plan instanceof UnresolvedTableValuedFunction) {
            var function = (UnresolvedTableValuedFunction) plan;
            if (function.name().size() != 1 || !TABLE_FUNCTIONS.contains(function.name().head().toLowerCase(Locale.ROOT))) {
                throw new UnsupportedOperationException("Unsupported table function");
            }
        }
        Iterator<Expression> expressions = plan.expressions().iterator();
        while (expressions.hasNext()) expression(expressions.next(), ctes, tables);
        Iterator<LogicalPlan> children = plan.children().iterator();
        while (children.hasNext()) plan(children.next(), ctes, tables);
    }

    private static String alias(String name) {
        return identifier(name.toLowerCase(Locale.ROOT));
    }

    private String resource(Seq<String> parts, boolean isNamespace) {
        return resource(parts, isNamespace, false, false);
    }

    private String resource(Seq<String> parts, boolean isNamespace, boolean allowMetadata, boolean allowBranch) {
        if (parts.size() < (isNamespace ? 0 : 1) || parts.size() > (isNamespace ? 7 : allowMetadata || allowBranch ? 9 : 8)) {
            throw new UnsupportedOperationException("Qualify the Polaris resource");
        }
        if (parts.nonEmpty() && (parts.head().equalsIgnoreCase("spark_catalog") || parts.head().equalsIgnoreCase("global_temp"))) {
            throw new UnsupportedOperationException("Only the managed Polaris catalog is available");
        }
        StringBuilder name = new StringBuilder(!isNamespace && parts.size() == 1 && !namespace.isEmpty() ? namespace : catalog);
        var values = parts.iterator();
        if (values.hasNext() && parts.head().equalsIgnoreCase(catalog)) values.next();
        while (values.hasNext()) name.append('.').append(identifier(values.next()));
        if (!isNamespace) {
            String[] segments = name.toString().split("\\.");
            String last = segments[segments.length - 1];
            boolean branch = branchTable(segments);
            if (segments.length > 3 && ((!allowBranch || !branch) &&
                    last.toLowerCase(Locale.ROOT).matches("(branch|tag|snapshot_id|at_timestamp)_.+"))) {
                throw new UnsupportedOperationException("Use VERSION AS OF for explicit historical reads");
            }
            boolean metadata = metadataTable(segments);
            if (segments.length < 3 || (metadata && !allowMetadata) ||
                    segments.length > (metadata || branch ? 9 : 8)) {
                throw new UnsupportedOperationException("Unsupported Iceberg table identifier");
            }
        }
        return name.toString();
    }

    private static boolean metadataTable(String[] segments) {
        return segments.length > 3 && ICEBERG_METADATA_TABLES.contains(segments[segments.length - 1].toLowerCase(Locale.ROOT));
    }

    private static boolean branchTable(String[] segments) {
        return segments.length > 3 && segments[segments.length - 1].matches("branch_[a-z_][a-z0-9_-]{0,120}");
    }

    private String tableWrite(String action, LogicalPlan plan) {
        String name = object(plan, true);
        if (branchTable(name.split("\\."))) {
            auditReference("branch", name.substring(name.lastIndexOf('.') + 8));
            return access("branchTable", action, name);
        }
        return access("table", action, name);
    }

    private String object(LogicalPlan plan) {
        return object(plan, false);
    }

    private String object(LogicalPlan plan, boolean allowBranch) {
        if (plan instanceof SubqueryAlias) return object(((SubqueryAlias)plan).child(), allowBranch);
        if (plan instanceof UnresolvedRelation) {
            var relation = (UnresolvedRelation)plan;
            if (!writeOptionsOnly(relation.options())) throw new UnsupportedOperationException("Unsupported relation options");
            return resource(relation.multipartIdentifier(), false, false, allowBranch);
        }
        if (plan instanceof UnresolvedIdentifier) return resource(((UnresolvedIdentifier)plan).nameParts(), false, false, allowBranch);
        if (plan instanceof UnresolvedTableOrView) return resource(((UnresolvedTableOrView)plan).multipartIdentifier(), false, false, allowBranch);
        if (plan instanceof UnresolvedTable) return resource(((UnresolvedTable)plan).multipartIdentifier(), false, false, allowBranch);
        if (plan instanceof UnresolvedView) return resource(((UnresolvedView)plan).multipartIdentifier(), false);
        throw new UnsupportedOperationException("Unsupported catalog object");
    }

    static boolean writeOptionsOnly(CaseInsensitiveStringMap options) {
        String required = options.get("__required_write_privileges__");
        return options.isEmpty() || (options.size() == 1 && required != null &&
                required.matches("(INSERT|UPDATE|DELETE)(,(INSERT|UPDATE|DELETE))*"));
    }

    private String namespace(LogicalPlan plan) {
        if (plan instanceof UnresolvedNamespace) return resource(((UnresolvedNamespace)plan).multipartIdentifier(), true);
        if (plan.getClass().getSimpleName().equals("CurrentNamespace")) return namespace.isEmpty() ? catalog : namespace;
        throw new UnsupportedOperationException("Unsupported catalog namespace");
    }

    private static void properties(scala.collection.Iterator<String> keys, Set<String> allowed) {
        while (keys.hasNext()) {
            var key = keys.next();
            if (!allowed.contains(key)) throw propertyDenied(key);
        }
    }

    private static UnsupportedOperationException propertyDenied(String key) {
        return new UnsupportedOperationException("Property '" + safeLabel(key) + "' is managed by the platform");
    }

    private static String safeLabel(String key) {
        return key.matches("[A-Za-z0-9_.-]{1,160}") ? key : "(invalid name)";
    }

    static boolean tablePropertiesAreRetentionManaged(Iterator<String> keys,
            scala.collection.immutable.Map<String, String> settings, boolean creating) {
        boolean retention = false;
        while (keys.hasNext()) {
            String key = keys.next();
            if (!key.equals(key.toLowerCase(Locale.ROOT)) || key.matches(".*(?:secret|password|token|credential|access[-_.]?key|private[-_.]?key).*")
                    || Set.of("write.data.path", "write.metadata.path", "write.folder-storage.location",
                            "write.location-provider.impl", "read.custom-location-provider.impl").contains(key)
                    || key.endsWith(".impl") || key.endsWith(".path") || key.endsWith(".location")) {
                throw propertyDenied(key);
            }
            String value = settings == null ? null : settings.apply(key);
            if (key.equals("format-version")) {
                if (value == null || !(creating ? Set.of("1", "2", "3") : Set.of("2", "3")).contains(value)) {
                    throw new UnsupportedOperationException("Property 'format-version' requires a supported non-decreasing version");
                }
            } else if (RETENTION_PROPERTIES.contains(key)) {
                retention = true;
                if (value != null) {
                    try {
                        if (Long.parseLong(value) < (key.endsWith("-ms") ? 0 : 1)) throw new NumberFormatException();
                    } catch (NumberFormatException failure) {
                        throw new UnsupportedOperationException("Invalid retention value for '" + key + "'");
                    }
                }
            } else if (!TABLE_PROPERTIES.contains(key) && TABLE_PROPERTY_PREFIXES.stream().noneMatch(key::startsWith)) {
                throw propertyDenied(key);
            }
        }
        return retention;
    }

    private static void tableSpec(TableSpecBase specification) {
        if (!(specification instanceof UnresolvedTableSpec) ||
                specification.external() || specification.location().nonEmpty() ||
                specification.serde().nonEmpty() || specification.provider().isEmpty() ||
                !specification.provider().get().equalsIgnoreCase("iceberg") ||
                ((UnresolvedTableSpec)specification).optionExpression().options().nonEmpty()) {
            throw new UnsupportedOperationException("Use a managed Iceberg table");
        }
        tablePropertiesAreRetentionManaged(specification.properties().keysIterator(), specification.properties(), true);
    }

    private static void validateSchema(StructType schema) {
        for (var field : schema.fields()) {
            if (field.metadata().contains("CURRENT_DEFAULT") || field.metadata().contains("EXISTS_DEFAULT")) {
                throw unsupportedColumnDefault();
            }
        }
    }

    private static UnsupportedOperationException unsupportedColumnDefault() {
        return new UnsupportedOperationException("The Iceberg 1.10.2 Spark 3.5 catalog cannot persist column DEFAULT values");
    }

    private static void validateColumnDefault(QualifiedColType column) throws Exception {
        // Scala's named accessor is a Java keyword. Inspect the expression without evaluating it.
        var value = (scala.Option<?>)QualifiedColType.class.getMethod("default").invoke(column);
        if (value.isDefined()) throw unsupportedColumnDefault();
    }

    private static Seq<String> extensionTable(LogicalPlan plan) {
        if (plan instanceof AddPartitionField) return ((AddPartitionField)plan).table();
        if (plan instanceof DropPartitionField) return ((DropPartitionField)plan).table();
        if (plan instanceof ReplacePartitionField) return ((ReplacePartitionField)plan).table();
        if (plan instanceof SetWriteDistributionAndOrdering) return ((SetWriteDistributionAndOrdering)plan).table();
        if (plan instanceof SetIdentifierFields) return ((SetIdentifierFields)plan).table();
        if (plan instanceof DropIdentifierFields) return ((DropIdentifierFields)plan).table();
        throw new UnsupportedOperationException("Unsupported Iceberg table operation");
    }

    private String maintenance(CallStatement call) throws Exception {
        var name = call.name();
        if (name.size() != 3 || !name.apply(0).equalsIgnoreCase(catalog) || !name.apply(1).equalsIgnoreCase("system")) {
            throw new UnsupportedOperationException("Use a managed Polaris system procedure");
        }
        operation = name.apply(2).toLowerCase(Locale.ROOT);
        var positional = maintenanceParameters(operation);
        var values = new LinkedHashMap<String, Expression>();
        var args = call.args().iterator();
        boolean named = call.args().nonEmpty() && call.args().head() instanceof NamedArgument;
        int index = 0;
        while (args.hasNext()) {
            var arg = args.next();
            if ((named && !(arg instanceof NamedArgument)) ||
                    (!named && (!(arg instanceof PositionalArgument) || index >= positional.size()))) {
                throw new UnsupportedOperationException("Unsupported maintenance argument list");
            }
            var key = named ? ((NamedArgument)arg).name().toLowerCase(Locale.ROOT) : positional.get(index++);
            var expression = named ? ((NamedArgument)arg).expr() : ((PositionalArgument)arg).expr();
            if (!positional.contains(key)) {
                throw new UnsupportedOperationException("Unsupported argument '" + safeLabel(key) + "' for " + catalog + ".system." +
                        operation + " (allowed: " + String.join(", ", positional) + ")");
            }
            if (values.putIfAbsent(key, expression) != null) throw argumentValue(key);
        }
        var table = stringLiteral(values.get("table"));
        var timestampSQL = new LinkedHashMap<String, String>();
        if (!relativeTimestampSQL.isEmpty()) timestampSQL.put("older_than", relativeTimestampSQL);
        for (String key : List.of("older_than", "timestamp")) {
            if (values.get(key) instanceof Literal && ((Literal)values.get(key)).value() instanceof UTF8String) {
                String input = stringLiteral(values.get(key));
                if (!input.matches("[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}:[0-9]{2}(?:\\.[0-9]{1,6})?(?:Z|[+-][0-9]{2}:[0-9]{2})?")) {
                    throw argumentValue(key);
                }
                String sql = "TIMESTAMP " + values.get(key).sql();
                values.put(key, new SparkSqlParser().parseExpression(sql));
                timestampSQL.put(key, sql);
            }
        }
        String action = maintenanceAction(operation, values);
        var defaults = new ArrayList<String>();
        if (operation.equals("expire_snapshots") && !values.containsKey("stream_results")) {
            defaults.add("stream_results");
            auditReference("safetyDefault", "stream_results");
        }
        if (operation.equals("remove_orphan_files")) {
            if (!values.containsKey("prefix_listing")) defaults.add("prefix_listing");
            if (!values.containsKey("dry_run")) defaults.add("dry_run");
            for (String key : defaults) auditReference("safetyDefault", key);
        }
        if (!timestampSQL.isEmpty() || !defaults.isEmpty()) {
            var arguments = new ArrayList<String>();
            values.forEach((key, value) -> arguments.add(key + " => " + timestampSQL.getOrDefault(key, value.sql())));
            defaults.forEach(key -> arguments.add(key + " => true"));
            rewritten = "CALL " + catalog + ".system." + operation + "(" + String.join(", ", arguments) + ")";
        }
        for (String key : List.of("branch", "to", "ref", "snapshot_id", "timestamp", "older_than", "wap_id")) {
            if (values.get(key) instanceof Literal) auditReference(key, ((Literal)values.get(key)).value());
        }
        var parts = new SparkSqlParser().parseMultipartIdentifier(table);
        if (parts.size() < 2) throw new UnsupportedOperationException("Qualify the maintenance table with its namespace");
        return access("table", action, resource(parts, false));
    }

    static String procedureBinding(CallStatement call, String catalog) throws Exception {
        var guard = new SqlGuard(catalog, "", Set.of());
        String target = guard.maintenance(call);
        if (!guard.rewritten.isEmpty()) throw new UnsupportedOperationException("Missing required maintenance safety arguments");
        return guard.operation + "@" + target.substring(target.lastIndexOf('\t') + catalog.length() + 2);
    }

    static String sessionSetting(LogicalPlan plan) {
        final String key;
        String value = null;
        if (plan instanceof SetCommand) {
            var setting = ((SetCommand)plan).kv();
            if (setting.isEmpty()) throw unsupportedSetting("");
            key = setting.get()._1();
            value = setting.get()._2().getOrElse(() -> null);
        } else if (plan instanceof ResetCommand) {
            key = ((ResetCommand)plan).config().getOrElse(() -> "");
        } else {
            throw unsupportedSetting("");
        }
        String lower = value == null ? "" : value.toLowerCase(Locale.ROOT);
        boolean readOrReset = value == null;
        boolean valid;
        switch (key) {
            case "spark.sql.sources.partitionOverwriteMode":
            case "spark.sql.iceberg.merge-schema":
            case "spark.sql.variable.substitute":
                valid = readOrReset ? plan instanceof SetCommand : lower.equals(key.endsWith("Mode") ? "dynamic" : "false");
                break;
            case "spark.sql.shuffle.partitions":
                valid = readOrReset || integerBetween(value, 1, 4000);
                break;
            case "spark.sql.adaptive.coalescePartitions.minPartitionSize":
            case "spark.sql.adaptive.advisoryPartitionSizeInBytes":
            case "spark.sql.files.maxPartitionBytes":
            case "spark.sql.files.openCostInBytes":
                valid = readOrReset || bytesBetween(lower, 1, 1L << 30);
                break;
            case "spark.sql.autoBroadcastJoinThreshold":
                valid = readOrReset || lower.equals("-1") || bytesBetween(lower, 0, 256L << 20);
                break;
            case "spark.sql.broadcastTimeout":
                valid = readOrReset || integerBetween(value, 0, 1800);
                break;
            case "spark.sql.adaptive.enabled":
            case "spark.sql.adaptive.coalescePartitions.enabled":
            case "spark.sql.adaptive.skewJoin.enabled":
            case "spark.sql.ansi.enabled":
            case "spark.sql.caseSensitive":
            case "spark.sql.iceberg.check-ordering":
            case "spark.sql.iceberg.handle-timestamp-without-timezone":
            case "spark.sql.iceberg.planning.preserve-data-grouping":
                valid = readOrReset || Set.of("true", "false").contains(lower);
                break;
            case "spark.sql.session.timeZone":
                valid = readOrReset || isTimeZone(value);
                break;
            case "spark.sql.legacy.timeParserPolicy":
            case "spark.sql.parquet.int96RebaseModeInRead":
            case "spark.sql.parquet.datetimeRebaseModeInRead":
                valid = readOrReset || Set.of("exception", "corrected", "legacy").contains(lower);
                break;
            case "spark.sql.iceberg.distribution-mode":
                valid = readOrReset || Set.of("none", "hash", "range").contains(lower);
                break;
            case "spark.sql.iceberg.compression-codec":
                valid = readOrReset || Set.of("none", "uncompressed", "snappy", "gzip", "zstd", "lz4", "lz4_raw", "brotli").contains(lower);
                break;
            case "spark.sql.iceberg.compression-level":
                valid = readOrReset || integerBetween(value, 0, 22);
                break;
            case "spark.wap.id":
            case "spark.wap.branch":
                valid = readOrReset || validReference(value);
                break;
            default: throw unsupportedSetting(key);
        }
        if (!valid) throw unsupportedSetting(key);
        return key;
    }

    private static boolean integerBetween(String value, long min, long max) {
        try {
            long parsed = Long.parseLong(value);
            return parsed >= min && parsed <= max;
        } catch (NumberFormatException invalid) {
            return false;
        }
    }

    private static boolean bytesBetween(String value, long min, long max) {
        try {
            long bytes = JavaUtils.byteStringAsBytes(value);
            return bytes >= min && bytes <= max;
        } catch (IllegalArgumentException invalid) {
            return false;
        }
    }

    private static boolean isTimeZone(String value) {
        try {
            ZoneId.of(value);
            return true;
        } catch (java.time.DateTimeException invalid) {
            return false;
        }
    }

    static void checkInsert(InsertIntoStatement insert) {
        if (insert.ifPartitionNotExists()) throw new UnsupportedOperationException("INSERT IF NOT EXISTS is unavailable for Iceberg");
        var partitions = insert.partitionSpec().valuesIterator();
        while (partitions.hasNext()) {
            if (partitions.next().isEmpty()) {
                throw new UnsupportedOperationException("Specify static values for identity partition columns, or omit PARTITION");
            }
        }
    }

    private static UnsupportedOperationException unsupportedSetting(String key) {
        return new UnsupportedOperationException("Session setting '" + safeLabel(key) + "' or its value is managed by the platform");
    }

    private void inspectRewriteOptions(Expression expression) {
        if (!(expression instanceof UnresolvedFunction)) throw invalidMaintenanceArguments();
        var map = (UnresolvedFunction)expression;
        if (map.nameParts().size() != 1 || !map.nameParts().head().equalsIgnoreCase("map") ||
                map.arguments().size() % 2 != 0 || map.arguments().size() > 48) throw argumentValue("options");
        var fields = map.arguments().iterator();
        var seen = new HashSet<String>();
        while (fields.hasNext()) {
            var key = stringLiteral(fields.next());
            var value = stringLiteral(fields.next());
            boolean valid;
            switch (key) {
                case "rewrite-all": case "partial-progress.enabled": case "remove-dangling-deletes":
                case "use-starting-sequence-number":
                    valid = Set.of("true", "false").contains(value);
                    break;
                case "max-concurrent-file-group-rewrites":
                    valid = integerBetween(value, 1, 32);
                    break;
                case "target-file-size-bytes": case "min-file-size-bytes":
                case "max-file-size-bytes": case "max-file-group-size-bytes":
                    valid = integerBetween(value, 1, 1L << 40);
                    break;
                case "min-input-files": case "partial-progress.max-commits": case "max-files-to-rewrite":
                    valid = integerBetween(value, 1, 1_000_000);
                    break;
                case "partial-progress.max-failed-commits": case "delete-file-threshold": case "output-spec-id":
                    valid = integerBetween(value, 0, 1_000_000);
                    break;
                case "delete-ratio-threshold":
                    valid = value.matches("(?:0(?:\\.[0-9]{1,8})?|1(?:\\.0{1,8})?)");
                    break;
                case "rewrite-job-order":
                    valid = Set.of("none", "bytes-asc", "bytes-desc", "files-asc", "files-desc").contains(value);
                    break;
                default:
                    throw new UnsupportedOperationException("Unsupported rewrite option '" + safeLabel(key) + "'");
            }
            if (!seen.add(key) || !valid) throw argumentValue(key);
            auditReference(key.replace('-', '_'), value);
        }
    }

    private static String stringLiteral(Expression expression) {
        if (!(expression instanceof Literal) || !(((Literal)expression).value() instanceof UTF8String)) {
            throw invalidMaintenanceArguments();
        }
        return ((Literal)expression).value().toString();
    }

    private static List<String> maintenanceParameters(String name) {
        switch (name) {
            case "rewrite_data_files": return List.of("table", "strategy", "sort_order", "options", "where");
            case "rewrite_position_delete_files": return List.of("table", "options", "where");
            case "rewrite_manifests": return List.of("table", "use_caching", "spec_id");
            case "expire_snapshots": return List.of("table", "older_than", "retain_last", "max_concurrent_deletes",
                    "stream_results", "snapshot_ids", "clean_expired_metadata");
            case "remove_orphan_files": return List.of("table", "older_than", "location", "dry_run",
                    "max_concurrent_deletes", "file_list_view", "equal_schemes", "equal_authorities",
                    "prefix_mismatch_mode", "prefix_listing");
            case "fast_forward": return List.of("table", "branch", "to");
            case "rollback_to_snapshot":
            case "cherrypick_snapshot":
            case "ancestors_of": return List.of("table", "snapshot_id");
            case "set_current_snapshot": return List.of("table", "snapshot_id", "ref");
            case "rollback_to_timestamp": return List.of("table", "timestamp");
            case "publish_changes": return List.of("table", "wap_id");
            default: throw new UnsupportedOperationException("Unsupported Iceberg maintenance procedure");
        }
    }

    private String maintenanceAction(String name, Map<String, Expression> values) throws Exception {
        if (values.containsKey("location") || values.containsKey("file_list_view")) {
            throw new UnsupportedOperationException("Argument '" +
                    (values.containsKey("location") ? "location" : "file_list_view") + "' is managed by the platform");
        }
        for (var entry : values.entrySet()) {
            var key = entry.getKey();
            var value = entry.getValue();
            boolean valid;
            switch (key) {
                case "table":
                    valid = value instanceof Literal && ((Literal)value).value() instanceof UTF8String;
                    break;
                case "options":
                    inspectRewriteOptions(value);
                    continue;
                case "where":
                    var filter = new SparkSqlParser().parseExpression(stringLiteral(value));
                    validateFilter(filter);
                    continue;
                case "strategy":
                    valid = Set.of("binpack", "sort").contains(stringLiteral(value));
                    break;
                case "sort_order":
                    valid = stringLiteral(value).matches("[A-Za-z0-9_.,() `-]{1,512}");
                    break;
                case "use_caching": case "clean_expired_metadata": case "dry_run":
                    valid = value instanceof Literal && ((Literal)value).value() instanceof Boolean;
                    break;
                case "prefix_listing": case "stream_results":
                    valid = literalBoolean(value, true);
                    break;
                case "spec_id": case "retain_last": case "max_concurrent_deletes":
                    valid = boundedInteger(value, key.equals("spec_id") ? 0 : 1,
                            key.equals("max_concurrent_deletes") ? 32 : Integer.MAX_VALUE);
                    break;
                case "older_than": case "timestamp":
                    valid = timestamp(value);
                    break;
                case "snapshot_ids":
                    valid = literalCollection(value, "array", SqlGuard::snapshotId, 64);
                    break;
                case "equal_schemes": case "equal_authorities":
                    valid = literalCollection(value, "map", SqlGuard::safeFileEquivalence, 32);
                    break;
                case "prefix_mismatch_mode":
                    valid = Set.of("ERROR", "IGNORE").contains(stringLiteral(value));
                    break;
                case "branch": case "to": case "ref": case "wap_id":
                    valid = reference(value);
                    break;
                case "snapshot_id":
                    valid = snapshotId(value);
                    break;
                default: throw argumentValue(key);
            }
            if (!valid) throw argumentValue(key);
        }
        switch (name) {
            case "rewrite_data_files": case "rewrite_position_delete_files": return "rewriteDataFiles";
            case "rewrite_manifests": return "rewriteManifests";
            case "expire_snapshots": return "expireSnapshots";
            case "remove_orphan_files":
                if (!literalBoolean(values.get("dry_run"), false)) return "previewOrphanFiles";
                if (values.containsKey("older_than") && !safeOrphanCutoff(values.get("older_than"))) {
                    throw new UnsupportedOperationException("Orphan deletion requires an older_than cutoff at least 3 days old");
                }
                return "deleteOrphanFiles";
            case "fast_forward":
                if (values.containsKey("branch") && values.containsKey("to")) return "snapshotManage";
                break;
            case "rollback_to_snapshot":
            case "cherrypick_snapshot":
                if (values.containsKey("snapshot_id")) return "snapshotManage";
                break;
            case "set_current_snapshot":
                if (values.containsKey("snapshot_id") != values.containsKey("ref")) return "snapshotManage";
                break;
            case "ancestors_of": return "snapshotRead";
            case "rollback_to_timestamp":
                if (values.containsKey("timestamp")) return "snapshotManage";
                break;
            case "publish_changes":
                if (values.containsKey("wap_id")) return "snapshotManage";
                break;
            default:
                break;
        }
        throw invalidMaintenanceArguments();
    }

    private static UnsupportedOperationException invalidMaintenanceArguments() {
        return new UnsupportedOperationException("Unsupported maintenance arguments");
    }

    private static UnsupportedOperationException argumentValue(String key) {
        return new UnsupportedOperationException("Unsupported value for maintenance argument '" + safeLabel(key) + "'");
    }

    private void validateFilter(Expression filter) {
        if (filter instanceof SubqueryExpression) throw argumentValue("where");
        expression(filter, Set.of(), new HashSet<>());
        var children = filter.children().iterator();
        while (children.hasNext()) {
            if (hasSubquery(children.next())) throw argumentValue("where");
        }
    }

    private static boolean hasSubquery(Expression expression) {
        if (expression instanceof SubqueryExpression) return true;
        var children = expression.children().iterator();
        while (children.hasNext()) if (hasSubquery(children.next())) return true;
        return false;
    }

    private static boolean literalCollection(Expression value, String type,
            java.util.function.Predicate<Expression> valid, int limit) {
        if (!(value instanceof UnresolvedFunction)) return false;
        var function = (UnresolvedFunction)value;
        if (function.nameParts().size() != 1 || !function.nameParts().head().equalsIgnoreCase(type)
                || function.arguments().isEmpty() || function.arguments().size() > limit
                || type.equals("map") && function.arguments().size() % 2 != 0) return false;
        var args = function.arguments().iterator();
        while (args.hasNext()) if (!valid.test(args.next())) return false;
        return true;
    }

    private static boolean safeFileEquivalence(Expression value) {
        return value instanceof Literal && ((Literal)value).value() instanceof UTF8String &&
                ((Literal)value).value().toString().matches("[A-Za-z0-9_.,-]{1,256}");
    }

    private static boolean reference(Expression value) {
        return value instanceof Literal && ((Literal)value).value() instanceof UTF8String &&
                validReference(((Literal)value).value().toString());
    }

    private static boolean snapshotId(Expression expression) {
        Object value = expression instanceof Literal ? ((Literal)expression).value() : null;
        return (value instanceof Integer || value instanceof Long) && ((Number)value).longValue() > 0;
    }

    private static boolean timestamp(Expression expression) {
        return expression instanceof Literal && ((Literal)expression).value() instanceof Long &&
                expression.dataType().equals(DataTypes.TimestampType);
    }

    private static boolean safeOrphanCutoff(Expression expression) {
        long limit = TimeUnit.MILLISECONDS.toMicros(System.currentTimeMillis()) - TimeUnit.DAYS.toMicros(3);
        return timestamp(expression) && (Long)((Literal)expression).value() <= limit;
    }

    private static boolean literalBoolean(Expression expression, boolean value) {
        return expression instanceof Literal && Boolean.valueOf(value).equals(((Literal)expression).value());
    }

    private static boolean boundedInteger(Expression expression, int min, int max) {
        Object value = expression instanceof Literal ? ((Literal)expression).value() : null;
        return value instanceof Integer && (Integer)value >= min && (Integer)value <= max;
    }

    private static String access(String scope, String action, String resource) {
        return scope + "\t" + action + "\t" + resource;
    }

    private static boolean validReference(String value) {
        return value.matches("[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}");
    }

    private void auditReference(String kind, Object value) {
        // Only typed reference names, IDs and dates. User expressions do not enter audit fields.
        if (value != null && auditReferences.size() < 32) {
            var selector = value.toString();
            if (selector.matches("[A-Za-z0-9_.:+ -]{1,128}")) {
                auditReferences.add("reference\t" + kind + "\t" + selector);
            }
        }
    }

    private void referenceChange(List<String> permissions, Seq<String> parts, String ref,
            String operation, scala.Option<Object> snapshot) {
        if (!validReference(ref)) throw new UnsupportedOperationException("Unsupported branch or tag name");
        this.operation = operation;
        var table = resource(parts, false);
        auditReference("ref", ref);
        if (snapshot.isDefined()) auditReference("snapshotId", snapshot.get());
        permissions.add(access("table", "referenceManage", table));
        if (ref.equalsIgnoreCase("main")) permissions.add(access("table", "snapshotManage", table));
    }

    private String qualify(String resource) {
        return resource.equals(catalog) ? "catalog" : "namespace";
    }

    private static String parent(String object) {
        return object.substring(0, object.lastIndexOf('.'));
    }

    static String inspect(String sql) throws Exception {
        return new SqlGuard("polaris", "", Set.of()).inspectStatement(sql);
    }

    private static LogicalPlan parse(String sql) throws Exception {
        SQLConf.get().setConfString("spark.sql.variable.substitute", "false");
        var spark = new SparkSqlParser();
        try {
            return spark.parsePlan(sql);
        } catch (Exception nativeError) {
            if (!(nativeError instanceof ParseException)) throw nativeError;
            try {
                return new IcebergSparkSqlExtensionsParser(spark).parsePlan(sql);
            } catch (Exception extensionError) {
                if (!(extensionError instanceof ParseException || extensionError instanceof IllegalStateException)) throw extensionError;
                throw nativeError;
            }
        }
    }

    // Iceberg 1.10.2 parses procedure arguments as constants. Resolve the supported relative cutoff
    // before parsing CALL, then sign the same timestamp literal the Driver independently validates.
    private String resolveRelativeCutoff(String sql) {
        if (!sql.toLowerCase(Locale.ROOT).contains("current_timestamp")) return sql;
        var lexer = new SqlBaseLexer(new UpperCaseCharStream(CharStreams.fromString(sql)));
        lexer.removeErrorListeners();
        var tokens = lexer.getAllTokens().stream().filter(token -> token.getChannel() == Token.DEFAULT_CHANNEL)
                .map(Token.class::cast).collect(java.util.stream.Collectors.toList());
        if (tokens.size() < 17 || !tokenIs(tokens, 0, "CALL") || !tokenIs(tokens, 1, catalog)
                || !tokenIs(tokens, 2, ".") || !tokenIs(tokens, 3, "system") || !tokenIs(tokens, 4, ".")
                || !(tokenIs(tokens, 5, "remove_orphan_files") || tokenIs(tokens, 5, "expire_snapshots"))
                || !tokenIs(tokens, 6, "(")) return sql;
        int depth = 0;
        for (int i = 7; i + 9 < tokens.size(); i++) {
            if (tokenIs(tokens, i, "(")) depth++;
            if (tokenIs(tokens, i, ")")) depth--;
            if (depth != 0 || !(tokenIs(tokens, i-1, "(") || tokenIs(tokens, i-1, ","))
                    || !tokenIs(tokens, i, "older_than") || !tokenIs(tokens, i+1, "=>")
                    || !tokenIs(tokens, i+2, "current_timestamp") || !tokenIs(tokens, i+3, "(")
                    || !tokenIs(tokens, i+4, ")") || !tokenIs(tokens, i+5, "-")
                    || !tokenIs(tokens, i+6, "INTERVAL") || !(tokenIs(tokens, i+9, ",") || tokenIs(tokens, i+9, ")"))) continue;
            String value = tokens.get(i+7).getText();
            if (!value.matches("[0-9]{1,6}")) throw argumentValue("older_than");
            var unit = tokens.get(i+8).getText().toUpperCase(Locale.ROOT);
            if (!unit.endsWith("S")) unit += "S";
            if (!Set.of("DAYS", "HOURS", "MINUTES", "SECONDS").contains(unit)) throw argumentValue("older_than");
            var cutoff = Instant.now().truncatedTo(ChronoUnit.MILLIS).minus(Long.parseLong(value), ChronoUnit.valueOf(unit));
            relativeTimestampSQL = "TIMESTAMP '" + cutoff + "'";
            int start = sql.offsetByCodePoints(0, tokens.get(i+2).getStartIndex());
            int end = sql.offsetByCodePoints(0, tokens.get(i+8).getStopIndex()+1);
            return sql.substring(0, start) + relativeTimestampSQL + sql.substring(end);
        }
        return sql;
    }

    private static boolean tokenIs(List<Token> tokens, int index, String literal) {
        Token token = tokens.get(index);
        String text = token.getText();
        if (token.getType() == SqlBaseLexer.BACKQUOTED_IDENTIFIER) {
            text = text.substring(1, text.length()-1);
        }
        return text.equalsIgnoreCase(literal);
    }

    private String inspectStatement(String sql) throws Exception {
        if (sql.matches("(?is)\\s*SHOW\\s+CURRENT\\s+NAMESPACE\\s*")) {
            return metadataAlias("ShowCurrentNamespace", "SELECT current_catalog() AS catalog, current_database() AS namespace");
        }
        if (sql.matches("(?is)\\s*SHOW\\s+CATALOGS\\s*")) {
            return metadataAlias("ShowCatalogs", "SELECT '" + catalog + "' AS catalog");
        }
        Set<String> tables = new TreeSet<>();
        List<String> permissions = new ArrayList<>();
        List<String> targets = new ArrayList<>();
        List<String> risks = new ArrayList<>();
        var parsed = parse(resolveRelativeCutoff(sql));
        Set<String> ctes = new HashSet<>();
        while (parsed instanceof UnresolvedWith) {
            var with = (UnresolvedWith)parsed;
            var relations = with.cteRelations().iterator();
            while (relations.hasNext()) {
                var item = relations.next();
                plan(item._2(), ctes, tables);
                ctes.add(alias(item._1()));
            }
            parsed = with.child();
        }
        String result = "command";
        if (parsed instanceof InsertIntoStatement) {
            var insert = (InsertIntoStatement) parsed;
            checkInsert(insert);
            String target = tableWrite(insert.overwrite() ? "overwrite" : "write", insert.table());
            permissions.add(target);
            if (insert.overwrite()) risks.add(risk("overwrite", target));
            plan(insert.query(), ctes, tables);
        } else if (parsed instanceof UpdateTable) {
            var update = (UpdateTable)parsed;
            String target = tableWrite("update", update.table());
            permissions.add(target);
            if (update.condition().isEmpty()) risks.add(risk("update-all", target));
        } else if (parsed instanceof DeleteFromTable) {
            var delete = (DeleteFromTable)parsed;
            String target = tableWrite("deleteRows", delete.table());
            permissions.add(target);
            if (delete.condition() instanceof Literal && Boolean.TRUE.equals(((Literal)delete.condition()).value())) {
                risks.add(risk("delete-all", target));
            }
        } else if (parsed instanceof TruncateTable) {
            String target = access("table", "deleteRows", object(((TruncateTable)parsed).table()));
            permissions.add(target);
            risks.add(risk("delete-all", target));
        } else if (parsed instanceof MergeIntoTable) {
            var merge = (MergeIntoTable)parsed;
            permissions.add(tableWrite("merge", merge.targetTable()));
            plan(merge.sourceTable(), ctes, tables);
        } else if (parsed instanceof CreateTable) {
            var create = (CreateTable)parsed;
            tableSpec(create.tableSpec());
            validateSchema(create.tableSchema());
            String name = object(create.name());
            targets.add(access("target", "table", name));
            permissions.add(access("namespace", "create", parent(name)));
        } else if (parsed instanceof CreateTableAsSelect) {
            var create = (CreateTableAsSelect)parsed;
            tableSpec(create.tableSpec());
            if (create.writeOptions().nonEmpty()) throw new UnsupportedOperationException("Unsupported write options");
            String name = object(create.name());
            targets.add(access("target", "table", name));
            permissions.add(access("namespace", "create", parent(name)));
            plan(create.query(), ctes, tables);
        } else if (parsed instanceof ReplaceTable || parsed instanceof ReplaceTableAsSelect) {
            String name;
            boolean create;
            if (parsed instanceof ReplaceTableAsSelect) {
                var rtas = (ReplaceTableAsSelect)parsed;
                tableSpec(rtas.tableSpec());
                name = object(rtas.name());
                if (rtas.writeOptions().nonEmpty()) throw new UnsupportedOperationException("Unsupported replacement write options");
                plan(rtas.query(), ctes, tables);
                create = rtas.orCreate();
            } else {
                var replace = (ReplaceTable)parsed;
                tableSpec(replace.tableSpec());
                name = object(replace.name());
                validateSchema(replace.tableSchema());
                create = replace.orCreate();
            }
            targets.add(access("target", create ? "replaceOrCreate" : "replace", name));
            permissions.add(access("namespace", "create", parent(name)));
            risks.add(risk("replace-table", access("table", "overwrite", name)));
        } else if (parsed instanceof CreateTableLikeCommand) {
            throw new UnsupportedOperationException("CREATE TABLE LIKE is unavailable for managed Iceberg; use reviewed SHOW CREATE TABLE output");
        } else if (parsed instanceof DropTable) {
            var drop = (DropTable)parsed;
            String target = access("table", drop.purge() ? "purge" : "delete", object(drop.child()));
            permissions.add(target);
            risks.add(risk(drop.purge() ? "purge" : "drop", target));
        } else if (parsed instanceof CreateView) {
            var create = (CreateView)parsed;
            properties(create.properties().keysIterator(), Set.of("comment"));
            String name = object(create.child());
            targets.add(access("target", "view", name));
            if (create.replace()) {
                permissions.add(access("view", "metadataWrite", name));
            }
            permissions.add(access("namespace", "create", parent(name)));
            plan(create.query(), ctes, tables);
        } else if (parsed instanceof CreateViewCommand) {
            var create = (CreateViewCommand)parsed;
            if (!create.viewType().toString().equals("LocalTempView") || create.name().nameParts().size() != 1 ||
                    create.properties().nonEmpty()) throw new UnsupportedOperationException("Use session temporary views");
            result = "temp\t" + alias(create.name().table());
            plan(create.plan(), ctes, tables);
        } else if (parsed instanceof AlterViewAs) {
            var alter = (AlterViewAs)parsed;
            permissions.add(access("view", "metadataWrite", object(alter.child())));
            plan(alter.query(), ctes, tables);
        } else if (parsed instanceof DropView) {
            String target = access("view", "delete", object(((DropView)parsed).child()));
            permissions.add(target);
            risks.add(risk("drop", target));
        } else if (parsed instanceof SetViewProperties || parsed instanceof UnsetViewProperties) {
            if (parsed instanceof SetViewProperties) {
                properties(((SetViewProperties)parsed).properties().keysIterator(), Set.of("comment"));
            } else {
                properties(((UnsetViewProperties)parsed).propertyKeys().iterator(), Set.of("comment"));
            }
            permissions.add(access("view", "metadataWrite", object(parsed.children().head())));
        } else if (parsed instanceof RenameTable) {
            var rename = (RenameTable)parsed;
            String source = object(rename.child());
            String target = rename.newName().size() == 1 ? parent(source) + "." + identifier(rename.newName().head()) : resource(rename.newName(), false);
            targets.add(access("target", "renameFrom", source));
            targets.add(access("target", "renameTo", target));
            permissions.add(access(rename.isView() ? "view" : "table", "metadataWrite", source));
            permissions.add(access("namespace", "create", parent(target)));
        } else if (parsed instanceof AddColumns || parsed instanceof DropColumns || parsed instanceof RenameColumn ||
                parsed instanceof AlterColumn || parsed instanceof SetTableProperties || parsed instanceof UnsetTableProperties) {
            var name = object(parsed.children().head());
            var settings = parsed instanceof SetTableProperties ? ((SetTableProperties)parsed).properties() : null;
            if (settings != null && (settings.contains("current-snapshot-id") || settings.contains("cherry-pick-snapshot-id"))) {
                if (settings.size() != 1) throw invalidMaintenanceArguments();
                var key = settings.keysIterator().next();
                var value = settings.apply(key);
                if (!value.matches("[1-9][0-9]{0,18}")) throw invalidMaintenanceArguments();
                auditReference("snapshot_id", value);
                operation = key.equals("current-snapshot-id") ? "set_current_snapshot_property" : "cherrypick_snapshot_property";
                permissions.add(access("table", "snapshotManage", name));
            } else {
                var keys = settings != null ? settings.keysIterator() : parsed instanceof UnsetTableProperties
                        ? ((UnsetTableProperties)parsed).propertyKeys().iterator() : null;
                if (keys != null && tablePropertiesAreRetentionManaged(keys, settings, false)) {
                    permissions.add(access("table", "expireSnapshots", name));
                }
                if (settings != null && settings.contains("format-version")) {
                    risks.add(risk("format-upgrade", access("table", "metadataWrite", name)));
                }
                if (parsed instanceof AlterColumn) {
                    var value = ((AlterColumn)parsed).setDefaultExpression();
                    if (value.isDefined()) throw unsupportedColumnDefault();
                }
                if (parsed instanceof AddColumns) {
                    var columns = ((AddColumns)parsed).columnsToAdd().iterator();
                    while (columns.hasNext()) {
                        validateColumnDefault(columns.next());
                    }
                }
                permissions.add(access("table", "metadataWrite", name));
            }
        } else if (parsed instanceof AddPartitionField || parsed instanceof DropPartitionField ||
                parsed instanceof ReplacePartitionField || parsed instanceof SetWriteDistributionAndOrdering ||
                parsed instanceof SetIdentifierFields || parsed instanceof DropIdentifierFields) {
            permissions.add(access("table", "metadataWrite", resource(extensionTable(parsed), false)));
        } else if (parsed instanceof CreateOrReplaceBranch) {
            var change = (CreateOrReplaceBranch)parsed;
            referenceChange(permissions, change.table(), change.branch(),
                    referenceOperation(change.create(), change.replace(), "branch"), change.branchOptions().snapshotId());
            auditOption("retentionMs", change.branchOptions().snapshotRefRetain());
            auditOption("minSnapshots", change.branchOptions().numSnapshots());
            auditOption("snapshotRetentionMs", change.branchOptions().snapshotRetain());
        } else if (parsed instanceof CreateOrReplaceTag) {
            var change = (CreateOrReplaceTag)parsed;
            referenceChange(permissions, change.table(), change.tag(),
                    referenceOperation(change.create(), change.replace(), "tag"), change.tagOptions().snapshotId());
            auditOption("retentionMs", change.tagOptions().snapshotRefRetain());
        } else if (parsed instanceof DropBranch) {
            var change = (DropBranch)parsed;
            referenceChange(permissions, change.table(), change.branch(), "drop_branch", scala.Option.empty());
        } else if (parsed instanceof DropTag) {
            var change = (DropTag)parsed;
            referenceChange(permissions, change.table(), change.tag(), "drop_tag", scala.Option.empty());
        } else if (parsed instanceof CreateNamespace) {
            var create = (CreateNamespace)parsed;
            properties(create.properties().keysIterator(), Set.of("comment"));
            String name = namespace(create.name());
            targets.add(access("target", "namespace", name));
            String resource = parent(name);
            permissions.add(access(qualify(resource), "create", resource));
        } else if (parsed instanceof DropNamespace) {
            var drop = (DropNamespace)parsed;
            if (drop.cascade()) throw new UnsupportedOperationException("Drop child objects first");
            String target = access("namespace", "delete", namespace(drop.namespace()));
            permissions.add(target);
            risks.add(risk("drop", target));
        } else if (parsed instanceof SetNamespaceProperties) {
            var set = (SetNamespaceProperties)parsed;
            properties(set.properties().keysIterator(), Set.of("comment"));
            permissions.add(access("namespace", "metadataWrite", namespace(set.namespace())));
        } else if (parsed instanceof CommentOnNamespace) {
            String name = namespace(parsed.children().head());
            permissions.add(access(qualify(name), "metadataWrite", name));
        } else if (parsed instanceof CommentOnTable) {
            permissions.add(access("table", "metadataWrite", object(parsed.children().head())));
        } else if (parsed instanceof RefreshTable) {
            permissions.add(access("table", "metadataRead", object(parsed.children().head())));
        } else if (parsed instanceof SetCommand || parsed instanceof ResetCommand) {
            operation = parsed instanceof SetCommand ? "set_session" : "reset_session";
            var key = sessionSetting(parsed);
            auditReference("setting", key);
            if (key.equals("spark.wap.branch")) {
                if (parsed instanceof ResetCommand) auditReference("wapBranchReset", "true");
                else {
                    var value = ((SetCommand)parsed).kv().get()._2();
                    if (value.isDefined()) auditReference("wapBranch", value.get());
                }
            }
            result = parsed instanceof SetCommand ? "metadata" : "command";
        } else if (parsed instanceof SetCatalogAndNamespace) {
            String selected = namespace(parsed.children().head());
            permissions.add(access(qualify(selected), "metadataRead", selected));
            result = "use\t" + selected;
        } else if (parsed instanceof ShowCreateTable || parsed instanceof DescribeRelation ||
                parsed instanceof ShowColumns || parsed instanceof ShowTableProperties) {
            if (parsed instanceof ShowCreateTable && ((ShowCreateTable)parsed).asSerde()) {
                throw new UnsupportedOperationException("Hive SerDe DDL is unavailable for Iceberg");
            }
            permissions.add(access("table", "metadataRead", object(parsed.children().head())));
            result = "metadata";
        } else if (parsed instanceof ShowTables || parsed instanceof ShowNamespaces ||
                parsed instanceof ShowViews || parsed instanceof DescribeNamespace) {
            String resource = namespace(parsed.children().head());
            permissions.add(access(qualify(resource), "metadataRead", resource));
            result = "metadata";
        } else if (parsed instanceof ExplainCommand) {
            plan(((ExplainCommand)parsed).logicalPlan(), ctes, tables);
            result = "metadata";
        } else if (parsed instanceof DescribeQueryCommand) {
            plan(((DescribeQueryCommand)parsed).plan(), ctes, tables);
            result = "metadata";
        } else if (parsed instanceof ShowPartitions) {
            permissions.add(access("table", "metadataRead", object(parsed.children().head())));
            result = "metadata";
        } else if (parsed instanceof ShowFunctions) {
            var functions = (ShowFunctions)parsed;
            if (!functions.systemScope() || !namespace(functions.namespace()).equals(catalog)) {
                throw new UnsupportedOperationException("Use SHOW FUNCTIONS without a namespace");
            }
            result = "metadata";
        } else if (parsed instanceof AnalyzeTable || parsed instanceof AnalyzeColumn || parsed instanceof AnalyzeTables) {
            throw new UnsupportedOperationException("ANALYZE TABLE is unavailable for managed Iceberg V2 tables");
        } else if (parsed instanceof CallStatement) {
            String target = maintenance((CallStatement)parsed);
            permissions.add(target);
            switch (operation) {
                case "rollback_to_snapshot":
                case "rollback_to_timestamp":
                case "set_current_snapshot":
                case "cherrypick_snapshot":
                case "fast_forward":
                case "publish_changes": risks.add(risk("snapshot-change", target)); break;
                case "expire_snapshots": risks.add(risk("expire", target)); break;
                case "remove_orphan_files":
                    if (target.startsWith("table\tdeleteOrphanFiles\t")) risks.add(risk("orphan-clean", target));
                    break;
                default: break;
            }
            result = "metadata";
        } else {
            plan(parsed, ctes, tables);
            result = "query";
        }
        if (parsed instanceof UpdateTable || parsed instanceof DeleteFromTable || parsed instanceof MergeIntoTable) {
            var expressions = parsed.expressions().iterator();
            while (expressions.hasNext()) expression(expressions.next(), ctes, tables);
        }
        if (tables.size() > 32) throw new UnsupportedOperationException("Too many input tables");
        for (String name : tables) {
            var segments = name.split("\\.");
            String scope = metadataTable(segments) ? "metadataTable" : branchTable(segments) ? "branchTable" : name.contains(".") ? "table" : "temp";
            if (scope.equals("branchTable")) auditReference("branch", segments[segments.length - 1].substring(7));
            permissions.add(access(scope, "read", name));
        }
        for (String table : historyTables) permissions.add(access("table", "snapshotRead", table));
        if (operation.isEmpty() && !historyTables.isEmpty()) operation = "time_travel";
        String statement = result.equals("query") ? "Select" : parsed.getClass().getSimpleName();
        permissions.add("statement\t" + statement);
        if (!operation.isEmpty()) permissions.add("operation\t" + operation);
        permissions.addAll(auditReferences);
        permissions.addAll(targets);
        permissions.addAll(risks);
        if (!rewritten.isEmpty()) {
            permissions.add("rewrite\t" + Base64.getEncoder().encodeToString(rewritten.getBytes(StandardCharsets.UTF_8)));
        }
        if (parsed instanceof DropBranch || parsed instanceof DropTag) {
            permissions.add(risk("drop-ref", permissions.get(0)));
        }
        if (operation.equals("set_current_snapshot_property") || operation.equals("cherrypick_snapshot_property") ||
                operation.equals("replace_branch") || operation.equals("create_or_replace_branch")) {
            permissions.add(risk("snapshot-change", permissions.get(0)));
        }
        return result + "\n" + String.join("\n", permissions);
    }

    private static String risk(String kind, String access) {
        return "risk\t" + kind + access.substring(access.lastIndexOf('\t'));
    }

    private String metadataAlias(String type, String sql) {
        return "metadata\n" + access("catalog", "metadataRead", catalog) + "\nstatement\t" + type +
                "\nrewrite\t" + Base64.getEncoder().encodeToString(sql.getBytes(StandardCharsets.UTF_8));
    }

    private static String referenceOperation(boolean create, boolean replace, String refType) {
        return (replace ? create ? "create_or_replace_" : "replace_" : "create_") + refType;
    }

    private void auditOption(String kind, scala.Option<Object> value) {
        if (value.isDefined()) auditReference(kind, value.get());
    }

    public static void main(String[] args) throws Exception {
        if (args.length == 2 && args[0].equals("--check")) {
            System.out.println(inspect(args[1]));
            return;
        }
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 18083), 16);
        server.setExecutor(Executors.newFixedThreadPool(2));
        server.createContext("/parse", exchange -> {
            int status = 400;
            byte[] response = "Unsupported or invalid Spark SQL.".getBytes(StandardCharsets.UTF_8);
            try {
                if (exchange.getRequestMethod().equals("POST")) {
                    byte[] body = exchange.getRequestBody().readNBytes(32769);
                    if (body.length <= 32768) {
                        String namespace = exchange.getRequestHeaders().getFirst("X-Sql-Namespace");
                        String catalog = exchange.getRequestHeaders().getFirst("X-Sql-Catalog");
                        String views = exchange.getRequestHeaders().getFirst("X-Sql-Temp-Views");
                        Set<String> tempViews = views == null || views.isEmpty() ? Set.of() : Set.of(views.split(","));
                        response = new SqlGuard(catalog == null ? "polaris" : catalog, namespace == null ? "" : namespace, tempViews)
                                .inspectStatement(new String(body, StandardCharsets.UTF_8))
                                .getBytes(StandardCharsets.UTF_8);
                        status = 200;
                    }
                }
            } catch (UnsupportedOperationException failure) {
                status = 422;
                response = failure.getMessage().getBytes(StandardCharsets.UTF_8);
            } catch (ParseException failure) {
                int line = (Integer)failure.start().line().getOrElse(() -> 0);
                int column = (Integer)failure.start().startPosition().getOrElse(() -> -1) + 1;
                var parameters = failure.getMessageParameters();
                var hint = parameters.getOrDefault("hint", "").replaceAll("[\\r\\n\\t]", " ").strip();
                var token = parameters.getOrDefault("error", "").strip();
                var detail = token.equals("end of input") || token.matches("'[\\p{Punct}]{1,3}'")
                        ? "Syntax error at " + token : "Unexpected SQL token";
                if (hint.toUpperCase(Locale.ROOT).matches(".*\\b(EXPECTING|EXTRA INPUT)\\b.*")) {
                    detail += " " + hint.replaceAll("'[^']{32,}'", "'…'");
                }
                if (detail.length() > 300) detail = detail.substring(0, 300);
                response = new ObjectMapper().writeValueAsBytes(Map.of("line", line, "column", column, "detail", detail));
            } catch (StackOverflowError ignored) {
                status = 422;
                response = "SQL is too deeply nested".getBytes(StandardCharsets.UTF_8);
            } catch (Exception | LinkageError ignored) {
                status = 500;
                response = "Spark SQL parser failed".getBytes(StandardCharsets.UTF_8);
            }
            try {
                exchange.sendResponseHeaders(status, response.length);
                exchange.getResponseBody().write(response);
            } finally {
                exchange.close();
            }
        });
        server.start();
    }
}
