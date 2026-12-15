"""Extract only the seven verified CI outputs, with no extra files or paths."""
from pathlib import Path
import re
import shutil
import sys
import zipfile


def unpack(version):
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version):
        raise ValueError("Invalid release version")
    expected = {f"spark-control-center{suffix}-{version}.tar"
                for suffix in ("", "-backend", "-object-storage", "-sql")}
    expected.update({f"spark-control-center-{version}.tgz",
                     f"kyuubi-0.1.0-scc.{version}.tgz",
                     f"spark-console-sql-guard-{version}.jar"})
    with zipfile.ZipFile("candidate.zip") as archive:
        if sorted(archive.namelist()) != sorted(expected):
            raise ValueError("Unexpected release assets or version mismatch")
        output = Path("release")
        output.mkdir()
        for item in archive.infolist():
            if not 0 < item.file_size < 2**31:
                raise ValueError(f"Invalid asset size for {item.filename}")
            with archive.open(item) as src, (output / item.filename).open("xb") as dst:
                shutil.copyfileobj(src, dst)


if __name__ == "__main__":
    unpack(sys.argv[1])
