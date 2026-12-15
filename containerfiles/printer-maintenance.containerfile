# Keep in sync with go.mod; CI and the Makefile pass it with --build-arg GO_VERSION=...
ARG GO_VERSION=1.27.3
# Cross-compile on the build machine's own platform: no emulation needed for arm64.
FROM --platform=$BUILDPLATFORM docker.io/library/golang:${GO_VERSION} AS build
ARG TARGETOS TARGETARCH
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /bin/printer-maintenance ./printer-maintenance/
# Owned by the runtime user, so a named volume mounted here is writable (STATE_FILE).
RUN mkdir /state

FROM scratch
COPY --from=build /bin/printer-maintenance /bin/printer-maintenance
COPY --from=build --chown=65532:65532 /state /state
# No user database in scratch, so a numeric non-root user
USER 65532:65532
ENTRYPOINT ["/bin/printer-maintenance"]
CMD ["run"]
