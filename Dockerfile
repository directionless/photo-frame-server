# Built by GoReleaser (dockers_v2) from the prebuilt static binary.
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/photo-frame-server /photo-frame-server
EXPOSE 8080
ENTRYPOINT ["/photo-frame-server"]
