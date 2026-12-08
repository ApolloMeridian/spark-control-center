package org.sparkconsole;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.time.Instant;
import java.util.Base64;
import java.util.Collections;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import java.util.WeakHashMap;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.apache.spark.sql.SparkSession;

final class DriverPolicy {
    static final String TICKET = "spark.sql.sparkconsole.authorizationToken";
    static final String SESSION = "spark.sql.sparkconsole.session";
    private static final Map<SparkSession, DriverPolicy> POLICIES = Collections.synchronizedMap(new WeakHashMap<>());
    private final String sqlHash;
    private final String sessionId;
    private final Map<String, String> bindings;
    private final String procedure;
    private final long expires;

    private DriverPolicy(String sessionId, String sqlHash, Map<String, String> bindings, String procedure, long expires) {
        this.sessionId = sessionId;
        this.sqlHash = sqlHash;
        this.bindings = bindings;
        this.procedure = procedure;
        this.expires = expires;
    }

    static void install(SparkSession session, String ticket) {
        // Keep the token outside Spark SQLConf, which can be captured in views.
        var conf = session.conf();
        String name = catalogName(session);
        var root = "spark.sql.catalog." + name;
        String catalog = conf.get(root + ".uri", "").replaceAll("/+$", "") + "\n" +
                conf.get(root + ".header.Polaris-Realm", "") + "\n" +
                conf.get(root + ".warehouse", "") + (name.equals("polaris") ? "" : "\n" + name);
        POLICIES.put(session, verify(ticket, conf.get(SESSION, ""), hash(catalog)));
    }

    static String catalogName(SparkSession session) {
        var name = session.conf().get("spark.sql.defaultCatalog", "");
        if (!name.matches("[a-z_][a-z0-9_]{0,127}") || Set.of("spark_catalog", "global_temp", "system").contains(name)) throw denied();
        return name;
    }

    static DriverPolicy forSession(SparkSession session) {
        DriverPolicy installed = POLICIES.get(session);
        if (installed == null || installed.expires <= Instant.now().getEpochSecond()) throw denied();
        return installed;
    }

    static DriverPolicy current() {
        // View expansion temporarily substitutes its captured SQLConf. Use
        // the active Spark session's current ticket for all catalog access.
        var active = SparkSession.getActiveSession();
        if (active.isEmpty()) throw denied();
        return forSession(active.get());
    }

    static String compactionBinding(SparkSession session) {
        var installed = POLICIES.get(session);
        if (installed != null) return forSession(session).binding("@compaction");
        // Iceberg clones the session for compaction workers. The clone keeps the
        // gateway's immutable run ID but cannot install or replace the parent ticket.
        var run = session.conf().get(SESSION, "");
        if (run.isEmpty()) return null;
        synchronized (POLICIES) {
            for (var entry : POLICIES.entrySet()) {
                var parent = entry.getKey();
                var policy = entry.getValue();
                if (parent != null && parent.sparkContext() == session.sparkContext() &&
                        policy.sessionId.equals(run) && policy.expires > Instant.now().getEpochSecond()) {
                    return policy.binding("@compaction");
                }
            }
        }
        return null;
    }

    private static DriverPolicy verify(String ticket, String session, String catalogHash) {
        try {
            String key = System.getenv("SPARK_CONSOLE_ENGINE_SIGNING_KEY");
            if (key == null || key.length() < 32 || session.isEmpty() || ticket.length() > 65536) throw denied();
            String[] parts = ticket.split("\\.", -1);
            if (parts.length != 2) throw denied();
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            byte[] expected = mac.doFinal(("spark-console-driver-v2\n" + parts[0]).getBytes(StandardCharsets.UTF_8));
            if (!MessageDigest.isEqual(expected, Base64.getUrlDecoder().decode(parts[1]))) throw denied();
            String[] fields = new String(Base64.getUrlDecoder().decode(parts[0]), StandardCharsets.UTF_8).split("\n", -1);
            long now = Instant.now().getEpochSecond();
            if (fields.length != 10) throw denied();
            long expiry = Long.parseLong(fields[6]);
            if (!fields[0].equals(session) || fields[1].isEmpty() || fields[2].isEmpty() || !fields[3].equals(catalogHash) ||
                    !fields[4].matches("[a-f0-9]{64}") || !fields[5].matches("[a-f0-9]{64}") ||
                    expiry <= now || expiry > now + 1860 || fields[7].isEmpty()) throw denied();
            Map<String, String> bindings = new HashMap<>();
            if (!fields[8].equals("-")) {
                for (String pair : fields[8].split(",")) {
                    String[] binding = pair.split("=", -1);
                    if (binding.length != 2 || !binding[1].matches("[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}(:(?:[0-9]+|metadata))?")) throw denied();
                    if (bindings.put(binding[0], binding[1]) != null) throw denied();
                }
            }
            if (!fields[9].equals("-")) {
                String[] target = fields[9].split("@", -1);
                if (target.length != 2 || !target[0].matches("[a-z_]+") || !bindings.containsKey(target[1]) ||
                        bindings.get(target[1]).contains(":")) throw denied();
            } else if (bindings.containsKey("@maintenance") || bindings.containsKey("@compaction")) {
                throw denied();
            }
            return new DriverPolicy(fields[0], fields[5], Map.copyOf(bindings), fields[9], expiry);
        } catch (Exception failure) {
            throw denied();
        }
    }

    boolean accepts(String sql) {
        return sqlHash.equals(hash(sql));
    }

    private static String hash(String value) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(value.getBytes(StandardCharsets.UTF_8));
            StringBuilder hash = new StringBuilder(64);
            for (byte octet : digest) hash.append(String.format("%02x", octet));
            return hash.toString();
        } catch (Exception failure) {
            throw denied();
        }
    }

    String binding(String resource) {
        return bindings.get(resource);
    }

    String procedure() {
        return procedure;
    }

    boolean allowsWapWrite() {
        return bindings.entrySet().stream().anyMatch(entry ->
                entry.getKey().startsWith("@wap:") && entry.getValue().equals(binding(entry.getKey().substring("@wap:".length()))));
    }

    static IllegalArgumentException denied() {
        return new IllegalArgumentException("Spark Console authorization ticket is missing, invalid, or expired.");
    }
}
