# The agent's container image: the released binary, the certificate
# authorities it checks an HTTPS answer against, and nothing else. There
# is no shell and no package in it.
#
# The build context holds redundanet-linux-amd64 and redundanet-linux-arm64,
# taken out of a release's archives, and ca-certificates.crt. The workflow
# `agent image` makes it from a published release whose archives the signed
# index lists; README.md beside this file says how to make it by hand.
FROM scratch
ARG TARGETARCH
ARG VERSION=dev
LABEL org.opencontainers.image.title="RedundaNet agent" \
      org.opencontainers.image.description="The RedundaNet 3 agent, to run beside a program in a pod or a container: encrypted, erasure-coded backup and an S3 interface on loopback" \
      org.opencontainers.image.source="https://github.com/adefilippo83/redundanet" \
      org.opencontainers.image.documentation="https://github.com/adefilippo83/redundanet/blob/main/agent/deploy/image/README.md" \
      org.opencontainers.image.licenses="GPL-3.0" \
      org.opencontainers.image.version="${VERSION}"
COPY --chmod=0755 redundanet-linux-${TARGETARCH} /usr/local/bin/redundanet
# No --chmod here: it would be given to the directories above the file as
# well, and the agent's user could not pass through them. The file keeps
# the mode it has in the build context, which is 0644.
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# The device's data: its identity, its settings and its own copy of the
# agent. A volume goes here; the directory is the agent's user's, so that a
# volume a container runtime makes from it is too.
ENV PATH=/usr/local/bin \
    REDUNDANET_DATA_DIR=/data
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/redundanet", "pod"]
