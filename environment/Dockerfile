# Convenience environment recipe for order 22925 (RustBucket).
# Not built by the finishing agent (Docker was unavailable); native Windows
# Go 1.24.2 + Python runs are the evidence-producing environment.
FROM golang:1.24-bookworm

RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 ca-certificates \
    && rm -rf /var/lib/apt/lists/*

ENV GOTOOLCHAIN=local \
    CGO_ENABLED=0 \
    GOWORK=off \
    GO111MODULE=on

WORKDIR /work
COPY . /work

# Default: run the official verifier against the reference workspace.
CMD ["python3", "verifier/verify.py", "--submission", "reference", "--rounds", "5", "--json", "/tmp/reference_verify.json"]
