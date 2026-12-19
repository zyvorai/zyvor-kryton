# Copyright 2026 Zyvor AI Labs · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
# Pinned by digest so builds are reproducible; bump via .github/dependabot.yml
# (docker ecosystem) or by re-resolving the tag's current digest.
FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go test ./... && \
    CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/krytond ./cmd/krytond && \
    CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/krytonctl ./cmd/krytonctl

# docker build --target mcp: the MCP server for AI agents (docs/MCP.md), stdio by default.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS mcp
LABEL io.modelcontextprotocol.server.name="io.github.zyvorai/kryton"
COPY --from=build /out/krytonctl /krytonctl
USER nonroot:nonroot
ENTRYPOINT ["/krytonctl", "mcp", "serve"]

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/krytond /krytond
COPY --from=build /out/krytonctl /krytonctl
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/krytond"]
