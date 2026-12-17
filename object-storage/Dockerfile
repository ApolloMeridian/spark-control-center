ARG BUILD_IMAGE=golang:1.26.12-alpine
ARG RUNTIME_IMAGE=python:3.12-slim-bookworm
FROM ${BUILD_IMAGE} AS build
WORKDIR /src
COPY object-storage/go.mod object-storage/go.sum ./
RUN --mount=type=cache,id=spark-control-center-go-mod,target=/go/pkg/mod,sharing=locked go mod download
COPY object-storage/ ./
RUN --mount=type=cache,id=spark-control-center-go-mod,target=/go/pkg/mod,sharing=locked --mount=type=cache,id=spark-control-center-go-build,target=/root/.cache/go-build,sharing=locked CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /object-storage ./cmd/server

FROM ${RUNTIME_IMAGE}
RUN python -m pip install --no-cache-dir --only-binary=:all: pyarrow==23.0.1 fastavro==1.12.1 numpy==2.4.3
COPY object-storage/preview.py /preview.py
COPY --from=build /object-storage /object-storage
USER 65532:65532
RUN /usr/bin/test -r /preview.py && OPENBLAS_NUM_THREADS=1 /usr/local/bin/python3 -I -B -c "import fastavro, pyarrow.compute, pyarrow.orc, pyarrow.parquet"
EXPOSE 8082
ENTRYPOINT ["/object-storage"]
