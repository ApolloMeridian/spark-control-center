"""Decode only bounded, in-memory objects. No path, key or credential is passed in."""
from array import array
import io
import json
import os
import resource
import signal
import socket
import struct
import sys
import time

GROUP_WIDTH = 8


def cap_limit(kind, ceiling):
    # A pod may already have a stricter soft or hard limit. Never raise either.
    soft, hard = resource.getrlimit(kind)
    limit = min(n for n in (ceiling, soft, hard) if n != resource.RLIM_INFINITY)
    resource.setrlimit(kind, (limit, limit))


def configure(serve):
    if not serve:
        try:
            os.nice(12)
        except OSError:
            # Some runtimes block priority changes. Pace and hard limits still apply.
            pass
    budget = int(os.environ.get("PREVIEW_DECODE_MIB", "72"))
    if not 32 <= budget <= 384:
        raise ValueError("invalid preview budget")
    if not serve:
        cap_limit(resource.RLIMIT_CPU, 6)
    cap_limit(resource.RLIMIT_AS, 768 << 20)
    cap_limit(resource.RLIMIT_CORE, 0)
    return budget


def cell(value):
    if value is None:
        return "NULL"
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, bytes):
        return value.hex()
    return str(value)


def display(value):
    if value is None or isinstance(value, bool):
        return value
    if isinstance(value, bytes):
        return value[:64].hex()
    return str(value)[:512]


def bound_decoder(extra=0):
    # Exclude the memory mappings of native libraries from the decode budget.
    try:
        with open("/proc/self/statm", encoding="ascii") as stat:
            virtual_size = int(stat.read().split()[0]) * os.sysconf("SC_PAGE_SIZE")
        cap_limit(resource.RLIMIT_AS, virtual_size + extra + (DECODE_MIB << 20))
    except (OSError, ValueError, IndexError):
        sys.exit(24)


class Pace:
    """Spread scan CPU over wall time without adding worker threads."""

    def __init__(self):
        self.cpu = time.process_time()
        self.wall = time.monotonic()

    def tick(self):
        used = time.process_time() - self.cpu
        if used < 0.015:
            return
        pause = used * 3 - (time.monotonic() - self.wall)
        if pause > 0:
            time.sleep(pause)
        self.cpu = time.process_time()
        self.wall = time.monotonic()


class Scan:
    def __init__(self, names, search):
        if not names or len(set(names)) != len(names):
            raise ValueError()
        self.names = names
        self.columns = names[:64]
        self.search = search
        self.budget = 384 * 1024
        self.rows = []
        self.hits = []
        self.scanned = self.matched = 0
        self.counts = []
        self.truncated = len(self.columns) < len(names)
        self.indices = range(len(names))
        self.pace = Pace()
        if search:
            self.keys = search["keys"]
            self.counts = [0] * len(self.keys)
            self.lookup = {key: 1 << i for i, key in enumerate(self.keys)}
            self.folded = [(key.casefold(), 1 << i) for i, key in enumerate(self.keys)]
            if "column" in search:
                col = search["column"]
                if not 0 <= col < len(self.columns):
                    raise ValueError()
                self.indices = [col]

    def bits(self, value):
        text = cell(value)
        if self.search["exact"]:
            return self.lookup.get(text, 0)
        text = text.casefold()
        return sum(bit for key, bit in self.folded if key in text)

    def count(self, mask, previous=0):
        # One bit per key. Repeated hits in the same row count once.
        if not previous:
            self.matched += 1
        mask &= ~previous
        while mask:
            low = mask & -mask
            self.counts[low.bit_length() - 1] += 1
            mask ^= low

    def record(self, row_number, column, get_row):
        if len(self.rows) >= 50 or self.budget <= 0:
            self.truncated = True
            return
        row = get_row()
        self.budget -= len(json.dumps(row))
        if self.budget < 0:
            self.truncated = True
            return
        self.rows.append(row)
        if self.search:
            self.hits.append({"row": row_number, "column": self.names[column][:200]})

    def avro(self, reader):
        for record in reader:
            self.scanned += 1
            if not self.scanned % 128:
                self.pace.tick()
            if not self.search and self.scanned > 50:
                self.truncated = True
                return
            col = None
            mask = 0
            if self.search:
                for i in self.indices:
                    found = self.bits(record[self.names[i]])
                    if found and not mask:
                        col = i
                    mask |= found
                if not mask:
                    continue
                self.count(mask)
            self.record(self.scanned, col, lambda: [display(record[k]) for k in self.columns])

    def arrow_matches(self, batch, indices):
        import pyarrow as pa
        import pyarrow.compute as pc

        # Small, bounded masks instead of a materialized table or a list of all hits.
        masks = [0] * batch.num_rows
        columns = [None] * batch.num_rows
        for local, i in enumerate(indices):
            arr = batch.column(local)
            if pa.types.is_integer(arr.type):
                arr = pc.cast(arr, pa.string())
            if pa.types.is_string(arr.type) or pa.types.is_large_string(arr.type):
                if arr.null_count:
                    arr = pc.fill_null(arr, "NULL")
                if self.search["exact"]:
                    indexes = pc.index_in(arr, value_set=pa.array(self.keys, type=arr.type))
                    for n in pc.indices_nonzero(pc.is_valid(indexes)).to_pylist():
                        if not masks[n]:
                            columns[n] = i
                        masks[n] |= 1 << indexes[n].as_py()
                else:
                    for key_idx, key in enumerate(self.keys):
                        found = pc.match_substring(arr, key, ignore_case=True)
                        for n in pc.indices_nonzero(found).to_pylist():
                            if not masks[n]:
                                columns[n] = i
                            masks[n] |= 1 << key_idx
            else:
                for n, v in enumerate(arr):
                    found = self.bits(v.as_py())
                    if found and not masks[n]:
                        columns[n] = i
                    masks[n] |= found
        return ((n, mask, columns[n]) for n, mask in enumerate(masks) if mask)

    def select_rows(self, read, expected):
        """Intersect each projection by physical row number, never by key."""
        remaining = 50 - len(self.rows) if self.budget > 0 else 0
        if not self.search:
            return [(n, None) for n in range(min(expected, remaining))]

        # One 32-bit mask per row in this row group only. Single-column
        # searches and narrow tables need no cross-group state.
        masks = None
        if len(self.indices) > GROUP_WIDTH:
            if expected > (DECODE_MIB << 20) // 4:
                raise MemoryError()
            masks = array("I", [0]) * expected
        first = {}
        for start in range(0, len(self.indices), GROUP_WIDTH):
            indices = self.indices[start:start + GROUP_WIDTH]
            seen = 0
            candidates = {}
            for batch in read(indices, 512):
                self.pace.tick()
                if seen + batch.num_rows > expected:
                    raise ValueError()
                for n, mask, col in self.arrow_matches(batch, indices):
                    position = seen + n
                    previous = masks[position] if masks is not None else 0
                    if masks is not None:
                        masks[position] = previous | mask
                    self.count(mask, previous)
                    if not previous and len(candidates) < remaining:
                        candidates[position] = col
                seen += batch.num_rows
                del batch
            if seen != expected:
                raise ValueError()
            first.update(candidates)
            first = dict(sorted(first.items())[:remaining])
        return list(first.items())

    def materialize(self, read, selected):
        # Reread the local, immutable input only for matching rows. Never
        # retain Arrow buffers from previous projections or rows in the output.
        if not selected:
            return
        rows = [[] for _ in selected]
        size = 512 if self.search else len(selected)
        for start in range(0, len(self.columns), GROUP_WIDTH):
            indices = range(start, min(start + GROUP_WIDTH, len(self.columns)))
            seen = current = 0
            for batch in read(indices, size):
                self.pace.tick()
                end = seen + batch.num_rows
                while current < len(selected) and selected[current][0] < end:
                    offset = selected[current][0] - seen
                    rows[current].extend(display(column[offset].as_py()) for column in batch.columns)
                    current += 1
                seen = end
                del batch
                if current == len(selected):
                    break
            if current != len(selected):
                raise ValueError()
        for (position, col), row in zip(selected, rows):
            self.record(self.scanned + position + 1, col, lambda: row)

    def block(self, read, expected):
        if not expected:
            return
        selected = self.select_rows(read, expected)
        self.materialize(read, selected)
        self.scanned += expected

    def arrow(self, reader, fmt):
        if fmt == "parquet":
            total = reader.metadata.num_rows
            for group in range(reader.num_row_groups):
                def read(indices, size):
                    names = [self.names[i] for i in indices]
                    for batch in reader.iter_batches(batch_size=size, row_groups=[group],
                                                     columns=names, use_threads=False):
                        if batch.schema.names != names:
                            raise NotImplementedError("ambiguous column projection")
                        yield batch
                        del batch

                self.block(read, reader.metadata.row_group(group).num_rows)
                if not self.search and (len(self.rows) == 50 or self.budget <= 0):
                    break
        else:
            total = reader.nrows
            for stripe in range(reader.nstripes):
                def read(indices, size):
                    nonlocal cached
                    names = [self.names[i] for i in indices]
                    if cached is not None:
                        block, cached = cached, None
                    else:
                        block = reader.read_stripe(stripe, columns=names)
                    if block.schema.names != names:
                        raise NotImplementedError("ambiguous column projection")
                    for start in range(0, block.num_rows, size):
                        yield block.slice(start, size)

                # ORC exposes the row count of a stripe only after reading it.
                # Consume the first projection on the first read.
                names = [self.names[i] for i in self.indices[:GROUP_WIDTH]]
                cached = reader.read_stripe(stripe, columns=names)
                self.block(read, cached.num_rows)
                if not self.search and (len(self.rows) == 50 or self.budget <= 0):
                    break
        if self.search and self.scanned != total:
            raise ValueError()
        self.truncated |= (self.matched if self.search else total) > len(self.rows)

    def result(self):
        return {"columns": [s[:200] for s in self.columns], "rows": self.rows,
                "truncated": self.truncated, "hits": self.hits,
                "scanned": self.scanned, "matched": self.matched, "counts": self.counts,
                "complete": bool(self.search)}


def preview(fmt, data, search=None):
    source = io.BytesIO(data)
    if fmt == "avro":
        import fastavro
        if not SERVE:
            bound_decoder()
        reader = fastavro.reader(source)
        scan = Scan([field["name"] for field in reader.writer_schema["fields"]], search)
        scan.avro(reader)
    elif fmt in ("parquet", "orc"):
        import pyarrow.compute
        import pyarrow.orc as orc
        import pyarrow.parquet as pq
        if not SERVE:
            bound_decoder()
        if fmt == "parquet":
            reader = pq.ParquetFile(source, thrift_string_size_limit=1048576, thrift_container_size_limit=100000)
            scan = Scan(reader.schema_arrow.names, search)
        else:
            reader = orc.ORCFile(source)
            scan = Scan(reader.schema.names, search)
        scan.arrow(reader, fmt)
    else:
        raise ValueError()
    return scan.result()


class CpuLimit(Exception):
    pass


def cpu_limit(*_):
    raise CpuLimit()


def decode(stream, fmt, size, searching):
    try:
        if fmt not in ("avro", "parquet", "orc") or not 0 < size <= 16 << 20:
            raise ValueError()
        search = json.loads(stream.readline(65536)) if searching else None
        data = stream.read(size)
        if len(data) != size:
            return 23, b""
        result = json.dumps(preview(fmt, data, search)).encode("ascii")
        if len(result) > 1 << 20:
            return 20, b""
        return 0, result
    except MemoryError:
        return 20, b""
    except NotImplementedError:
        return 21, b""
    except (ValueError, EOFError, OSError, OverflowError):
        return 22, b""
    except ImportError:
        return 25, b""
    except CpuLimit:
        return 26, b""
    except Exception:
        # Never emit Arrow/Avro errors containing object data.
        return 1, b""


def serve():
    # Import once, before calculating the fixed address-space ceiling. Never
    # recalculate from a previous request's high-water mark.
    import fastavro
    import pyarrow.compute
    import pyarrow.orc
    import pyarrow.parquet
    bound_decoder(16 << 20)
    signal.signal(signal.SIGPROF, cpu_limit)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    signal.signal(signal.SIGALRM, lambda *_: os._exit(27))
    path = "/run/scc-preview/decoder.sock"
    os.umask(0o077)
    with socket.socket(socket.AF_UNIX) as server:
        try:
            os.unlink(path)
        except FileNotFoundError:
            pass
        server.bind(path)
        server.listen(1)
        print("preview decoder ready", flush=True)
        while True:
            conn, _ = server.accept()
            with conn:
                conn.settimeout(25)
                try:
                    # The hard wall watchdog also covers native code that
                    # doesn't return to Python to process SIGPROF.
                    signal.setitimer(signal.ITIMER_REAL, 27)
                    with conn.makefile("rb") as stream:
                        fmt, size, search = stream.readline(64).split()
                        started = time.process_time()
                        signal.setitimer(signal.ITIMER_PROF, 6)
                        try:
                            status, payload = decode(stream, fmt.decode("ascii"), int(size), search == b"1")
                        except CpuLimit:
                            status, payload = 26, b""
                        finally:
                            signal.setitimer(signal.ITIMER_PROF, 0)
                    cpu_ms = int((time.process_time() - started) * 1000)
                    conn.sendall(struct.pack(">BI", status, cpu_ms) + payload)
                except (ValueError, OSError):
                    pass
                finally:
                    payload = None
                    signal.setitimer(signal.ITIMER_REAL, 0)


if __name__ == "__main__":
    SERVE = sys.argv[1:] == ["serve"]
    try:
        DECODE_MIB = configure(SERVE)
    except (OSError, ValueError):
        sys.exit(24)
    if SERVE:
        serve()
    else:
        code, output = decode(sys.stdin.buffer, sys.argv[1], int(sys.argv[2]), sys.argv[3:] == ["search"])
        sys.stdout.buffer.write(output)
        sys.exit(code)
