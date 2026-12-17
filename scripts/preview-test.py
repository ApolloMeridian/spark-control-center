"""Run inside the shipped storage image with the production decoder limits."""
import io
import json
import random
import socket
import subprocess
import sys

import fastavro
import pyarrow as pa
import pyarrow.orc as orc
import pyarrow.parquet as parquet

rows = [{"id": i, "name": "test"} for i in range(4133)]
rows[3000]["name"] = "x" * 600 + "KeyABC"
rows[-1]["name"] = "KEYabc"
table = pa.Table.from_pylist(rows)
schema = {
    "type": "record",
    "name": "test",
    "fields": [{"type": "long", "name": "id"}, {"type": "string", "name": "name"}],
}

env = {"OPENBLAS_NUM_THREADS": "1", "OMP_NUM_THREADS": "1", "ARROW_DEFAULT_MEMORY_POOL": "system"}


def command(fmt, data):
    return [sys.executable, "-I", "-B", "/preview.py", fmt, str(len(data))]


def decode(fmt, data, key=None, **kwargs):
    search = {"keys": key if isinstance(key, list) else [key], "exact": False, **kwargs}
    header = (json.dumps(search) + "\n").encode() if key else b""
    if sys.argv[1:] == ["socket"]:
        with socket.socket(socket.AF_UNIX) as client:
            client.settimeout(28)
            client.connect("/run/scc-preview/decoder.sock")
            client.sendall(f"{fmt} {len(data)} {int(bool(key))}\n".encode() + header + data)
            client.shutdown(socket.SHUT_WR)
            with client.makefile("rb") as reply:
                status = reply.read(5)
                assert len(status) == 5 and status[0] == 0, (fmt, status)
                return json.loads(reply.read())
    args = command(fmt, data) + (["search"] if key else [])
    return json.loads(subprocess.check_output(args, input=header + data, env=env, timeout=26))


for fmt in ["avro", "parquet", "orc"]:
    buf = io.BytesIO()
    if fmt == "avro":
        fastavro.writer(buf, schema, rows)
    elif fmt == "parquet":
        parquet.write_table(table, buf, row_group_size=1100)
    else:
        orc.write_table(table, buf, stripe_size=8192, batch_size=128)
    data = buf.getvalue()
    # Exercise the actual script with priority changes denied and an inherited
    # address-space ceiling below the normal 768 MiB cap.
    restricted = """
import os, resource, runpy, sys
def denied(_):
    raise PermissionError()
os.nice = denied
resource.setrlimit(resource.RLIMIT_AS, (512 << 20, 512 << 20))
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""
    args = command(fmt, data)
    limited = subprocess.check_output(args[:3] + ["-c", restricted] + args[3:], input=data, env=env, timeout=26)
    result = decode(fmt, data)
    assert json.loads(limited) == result
    assert result["truncated"] and len(result["rows"]) == 50
    assert result["columns"] == ["id", "name"] and result["rows"][1][0] == "1"
    hits = decode(fmt, data, "keyabc")
    assert hits["complete"] and hits["scanned"] == len(rows)
    assert hits["hits"] == [{"row": 3001, "column": "name"}, {"row": 4133, "column": "name"}]
    assert hits["rows"][0][1] == "x" * 512
    last = decode(fmt, data, "KEYabc", exact=True, column=1)
    assert last["complete"] and last["rows"] == [["4132", "KEYabc"]]
    missing = decode(fmt, data, "KEYabc", exact=True, column=0)
    assert missing["complete"] and not missing["rows"] and missing["scanned"] == len(rows)
    capped = decode(fmt, data, ["test", "KEYabc", "missing", "1"], exact=True)
    assert capped["complete"] and len(capped["rows"]) == 50
    assert capped["scanned"] == 4133 and capped["matched"] == 4132
    assert capped["counts"] == [4131, 1, 0, 1]
    overlapping = decode(fmt, data, ["abc", "keyabc", "xyz"])
    assert overlapping["counts"] == [2, 2, 0] and overlapping["matched"] == 2
    for content in (data[:-10], b"invalid"):
        bad = subprocess.run(command(fmt, data), input=content, env=env, capture_output=True, timeout=12)
        assert bad.returncode == 23 and not bad.stdout
    invalid = subprocess.run(command(fmt, b"invalid"), input=b"invalid", env=env, capture_output=True, timeout=12)
    assert invalid.returncode == 22 and not invalid.stdout
    setup = subprocess.run(command(fmt, data), input=data, env={**env, "PREVIEW_DECODE_MIB": "0"},
                           capture_output=True, timeout=12)
    assert setup.returncode == 24 and not setup.stdout
    print("PASS:", fmt, "preview and full-file search")

# The compressed size is only about 2.34 MiB. Reading all column pages at
# once exceeded the default 72 MiB decoder budget on this ZSTD row group.
buf = io.BytesIO()
rng = random.Random(42)
n = 8000
payload = pa.array([rng.randbytes(296) for _ in range(n)])
repeated = pa.array(["abcdef0123456789" * 8] * n)
wide = pa.table({"payload": payload, **{f"c{i}": repeated for i in range(64)}})
parquet.write_table(wide, buf, compression="zstd", use_dictionary=False)
data = buf.getvalue()
assert parquet.ParquetFile(buf).metadata.row_group(0).total_byte_size > 64 << 20
sample = decode("parquet", data)
assert 0 < len(sample["rows"]) <= 50 and len(sample["columns"]) == 64
assert sample["rows"][0][0] == payload[0].as_py()[:64].hex()
assert sample["rows"][0][-1] == repeated[0].as_py()
for opts in ({"column": 1}, {}):
    hits = decode("parquet", data, [repeated[0].as_py(), "absent"], exact=True, **opts)
    assert hits["complete"] and hits["counts"] == [n, 0] and hits["matched"] == n
    assert hits["rows"] == sample["rows"]
print("PASS: wide ZSTD Parquet, full counts past the output budget")

# A later column group has an earlier matching row and a duplicate key.
# The final column is searchable even though it is outside the sample.
n = 1200
fields = {f"c{i}": ["-"] * n for i in range(66)}
fields["c1"][500] = fields["c12"][500] = "alpha"
fields["c65"][500] = fields["c65"][1] = "beta"
fields["c65"][-1] = "alpha"
for fmt in ("parquet", "orc"):
    buf = io.BytesIO()
    if fmt == "parquet":
        parquet.write_table(pa.table(fields), buf, row_group_size=600, compression="zstd")
    else:
        orc.write_table(pa.table(fields), buf, stripe_size=8192, batch_size=128)
    data = buf.getvalue()
    hits = decode(fmt, data, ["alpha", "beta"], exact=True)
    assert hits["counts"] == [2, 2] and hits["matched"] == 3 and hits["scanned"] == n
    assert hits["hits"] == [{"row": 2, "column":"c65"}, {"row":501, "column":"c1"},
                            {"row":1200, "column":"c65"}]
    assert hits["rows"][1][12] == "alpha"
    assert decode(fmt, data, "alpha", exact=True, column=12)["counts"] == [1]
    print("PASS:", fmt, "ordered, deduplicated cross-group matches")
