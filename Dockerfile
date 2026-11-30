# Packs a prebuilt static binary from `make dist`. Build it with dist/ as the
# context: `make image`, or the release workflow.
FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION
ARG TARGETOS
ARG TARGETARCH
COPY photo-frame-server_${VERSION}_${TARGETOS}_${TARGETARCH} /photo-frame-server
EXPOSE 8080
ENTRYPOINT ["/photo-frame-server"]
