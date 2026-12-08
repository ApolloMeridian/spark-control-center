package org.sparkconsole;

import java.util.Arrays;
import java.util.Map;
import org.apache.iceberg.HasTableOperations;
import org.apache.iceberg.spark.SparkCatalog;
import org.apache.iceberg.spark.source.SparkTable;
import org.apache.spark.sql.catalyst.analysis.NoSuchTableException;
import org.apache.spark.sql.catalyst.analysis.TableAlreadyExistsException;
import org.apache.spark.sql.connector.catalog.Identifier;
import org.apache.spark.sql.connector.catalog.StagedTable;
import org.apache.spark.sql.connector.catalog.Table;
import org.apache.spark.sql.connector.expressions.Transform;
import org.apache.spark.sql.types.StructType;

public final class ManagedSparkCatalog extends SparkCatalog {
    @Override
    public StagedTable stageCreateOrReplace(Identifier identifier, StructType schema, Transform[] transforms, Map<String, String> props) {
        var policy = DriverPolicy.current();
        var name = buildIdentifier(identifier).toString();
        try {
            if ("00000000-0000-0000-0000-000000000000".equals(policy.binding("@create:" + name))) {
                return super.stageCreate(identifier, schema, transforms, props);
            }
            return stageReplace(identifier, schema, transforms, props);
        } catch (NoSuchTableException | TableAlreadyExistsException conflict) {
            throw new IllegalArgumentException("Iceberg replacement target changed before staging", conflict);
        }
    }

    @Override
    public StagedTable stageReplace(Identifier identifier, StructType schema, Transform[] transforms, Map<String, String> props)
            throws NoSuchTableException {
        var policy = DriverPolicy.current();
        var name = buildIdentifier(identifier).toString();
        var expected = policy.binding("@replace:" + name);
        if (expected == null || !expected.equals(policy.binding(name))) throw DriverPolicy.denied();
        var staged = super.stageReplace(identifier, schema, transforms, props);
        if (!(staged instanceof SparkTable) || !(((SparkTable)staged).table() instanceof HasTableOperations) ||
                !expected.equals(((HasTableOperations)((SparkTable)staged).table()).operations().current().uuid())) {
            staged.abortStagedChanges();
            throw DriverPolicy.denied();
        }
        return staged;
    }

    @Override
    public Table loadTable(Identifier identifier) throws NoSuchTableException {
        var parts = identifier.namespace();
        if (parts.length < 2 || !identifier.name().startsWith("branch_")) return super.loadTable(identifier);
        var base = Identifier.of(Arrays.copyOf(parts, parts.length - 1), parts[parts.length - 1]);
        var policy = DriverPolicy.current();
        var expected = policy.binding("@branch:" + buildIdentifier(identifier));
        if (expected == null || !expected.equals(policy.binding(buildIdentifier(base).toString()))) throw DriverPolicy.denied();
        var table = super.loadTable(base);
        if (!(table instanceof SparkTable)) throw DriverPolicy.denied();
        var sparkTable = (SparkTable)table;
        String branch = identifier.name().substring(7);
        var ref = sparkTable.table().refs().get(branch);
        if (ref == null || !ref.isBranch()) throw new NoSuchTableException(identifier);
        return sparkTable.copyWithBranch(branch);
    }

    @Override
    public Table loadTable(Identifier identifier, String version) throws NoSuchTableException {
        requireHistory(identifier);
        return super.loadTable(identifier, version);
    }

    @Override
    public Table loadTable(Identifier identifier, long timestamp) throws NoSuchTableException {
        requireHistory(identifier);
        return super.loadTable(identifier, timestamp);
    }

    private void requireHistory(Identifier identifier) {
        var policy = DriverPolicy.current();
        var name = buildIdentifier(identifier).toString();
        var expected = policy.binding("@history:" + name);
        if (expected == null || !expected.equals(policy.binding(name))) throw DriverPolicy.denied();
    }

    @Override
    public boolean purgeTable(Identifier identifier) {
        // Use Polaris's authorized purge operation. SparkCatalog's default
        // unregisters first and deletes files on the Driver.
        if (!(icebergCatalog() instanceof ManagedRESTCatalog)) throw DriverPolicy.denied();
        return icebergCatalog().dropTable(buildIdentifier(identifier), true);
    }
}
