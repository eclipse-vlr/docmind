# syntax=docker/dockerfile:1
FROM golang:1.27.3-bookworm AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=proxy_ca \
    if [ -s /run/secrets/proxy_ca ]; then export SSL_CERT_FILE=/run/secrets/proxy_ca; fi; \
    go mod download
COPY . .

FROM source AS test
RUN apt-get update && apt-get install -y --no-install-recommends poppler-utils util-linux tesseract-ocr tesseract-ocr-rus tesseract-ocr-eng nodejs \
    && rm -rf /var/lib/apt/lists/*
RUN node --test tests/frontend/workspace.test.js tests/frontend/usage.test.js \
    && go vet ./... && go test -race -count=1 ./...

FROM source AS build
RUN CGO_ENABLED=0 go build -trimpath -o /out/docmind-api ./cmd/api \
    && CGO_ENABLED=0 go build -trimpath -o /out/docmind-migrate ./cmd/migrate \
    && CGO_ENABLED=0 go build -trimpath -o /out/docmind-worker ./cmd/worker \
    && CGO_ENABLED=0 go build -trimpath -o /out/docmind-search ./cmd/search \
    && CGO_ENABLED=0 go build -trimpath -o /out/docmind-reindex ./cmd/reindex \
    && mkdir -p /out/storage

FROM scratch AS runtime
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/docmind-api /docmind-api
COPY --from=build /out/docmind-migrate /docmind-migrate
COPY --from=build /out/docmind-search /docmind-search
COPY --from=build /out/docmind-reindex /docmind-reindex
COPY --from=build --chown=65532:65532 /out/storage/ /data/documents/
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/docmind-api"]

FROM debian:bookworm-slim AS worker
RUN apt-get update && apt-get install -y --no-install-recommends poppler-utils util-linux tesseract-ocr tesseract-ocr-rus tesseract-ocr-eng ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/docmind-worker /docmind-worker
COPY --from=build --chown=65532:65532 /out/storage/ /data/documents/
USER 65532:65532
ENTRYPOINT ["/docmind-worker"]

# Offline evaluation tools are separate from the application runtime images.
FROM python:3.13-slim-bookworm AS evaluation
WORKDIR /eval
COPY --from=build /out/docmind-search /docmind-search
COPY --from=source /src /eval/source
COPY scripts /eval/scripts
COPY testdata /eval/testdata
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
ENTRYPOINT ["python", "/eval/scripts/evaluate.py"]

FROM source AS demo-build
RUN CGO_ENABLED=0 go build -trimpath -o /out/demo ./cmd/demo

FROM scratch AS demo
COPY --from=demo-build /out/demo /demo
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/demo"]

# Preserve the existing default docker build target.
FROM runtime AS final
