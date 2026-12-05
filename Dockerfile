FROM alpine:3.20

RUN apk --no-cache add \
    aws-cli \
    bash \
    ca-certificates \
    curl \
    git \
    git-subtree \
    jq \
    yq

COPY bin/linux/hubctl /usr/local/bin/hubctl
RUN ln -s /usr/local/bin/hubctl /usr/local/bin/hub

ENTRYPOINT ["hubctl"]
