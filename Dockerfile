FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 charger \
    && adduser -D -H -u 10001 -G charger charger \
    && mkdir -p /data /etc/gzu-charger \
    && chown charger:charger /data
COPY --chmod=0755 charger /usr/local/bin/charger
WORKDIR /data
ENV CHARGER_CONFIG=/etc/gzu-charger/config.yaml \
    CHARGER_STATS_DB=/data/visits.sqlite \
    TZ=Asia/Shanghai
USER 10001:10001
EXPOSE 8767
ENTRYPOINT ["/usr/local/bin/charger"]
