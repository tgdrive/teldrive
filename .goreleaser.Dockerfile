FROM alpine:3.23 AS cache
RUN mkdir -p /cache/images

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=cache --chown=65532:65532 /cache/ /var/cache/teldrive/
ENV TELDRIVE_CACHE_IMAGES_DIRECTORY=/var/cache/teldrive/images
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/teldrive /usr/bin/teldrive
EXPOSE 8080
ENTRYPOINT ["/usr/bin/teldrive"]
CMD ["serve"]
