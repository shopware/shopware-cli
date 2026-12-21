ARG PHP_VERSION=8.3
# The development image is built on a local base, see the docker-image task in mise.toml.
ARG BASE_IMAGE=ghcr.io/shopware/shopware-cli-base:${PHP_VERSION}

FROM ${BASE_IMAGE}

ARG TARGETPLATFORM

COPY $TARGETPLATFORM/shopware-cli /usr/local/bin/

# A CLI in this image runs its tools directly and never starts a container.
ENV SHOPWARE_CLI_TOOLING_CONTEXT=1

# Keep the first two entries in line with CLIImageProgramEntrypoint in
# internal/orchestration/container.go.
ENTRYPOINT ["/entrypoint", "/usr/local/bin/entrypoint.sh", "/usr/local/bin/shopware-cli"]
CMD ["--help"]
