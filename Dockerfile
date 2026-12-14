# Copyright 2026 Zen Mesh
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Build stage
# Builder toolchain pinned by digest (golang:1.27.5-ALPINE). The module
# declares `go 1.27.5`; the release contract (project.yaml goVersion, README,
# .github workflow go-version pins) all declare Go 1.27.
#
# THE BASE VARIANT IS PART OF THE PIN, not an incidental detail. The build
# stage runs `apk add`, so the builder MUST be an Alpine image. Dependabot
# #12 replaced this digest with sha256:8201530… — which reports go1.27.2 but
# is Debian trixie, so `apk` does not exist and every image build fails at
# this line with `apk: not found`. The digest was therefore reverted to the
# Alpine variant of the SAME Go version.
#
# 1.27.5 carries the GO-2026-7037/7049/7051/7052 net/http(+http2),
# GO-2026-7039 mime/multipart, and GO-2026-7038 encoding/json fixes
# (govulncheck fails the CI check on a 1.27.4 toolchain since 2026-12-14);
# the prior 1.27.4 bump had carried the GO-2026-6859 net/http fix the same
# way. The 1.27.5 bump re-verified the base OS (Alpine, /sbin/apk present)
# and amd64+arm64 coverage before pinning, per the contract below.
#
# A future bump must re-verify the base OS (cat /etc/os-release) and not
# just the Go version. This is also why the release path is not merely a
# version bump.
FROM golang@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder

WORKDIR /build

# Install build dependencies
RUN apk add --no-cache git make

# Copy go mod files
COPY go.mod go.sum* ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build optimized binary
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE
ARG TARGETOS=linux
ARG TARGETARCH=amd64

# Build for target architecture (defaults to linux/amd64 for single-arch builds)
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags "-s -w \
        -X 'main.version=${VERSION}' \
        -X 'main.commit=${COMMIT}' \
        -X 'main.buildDate=${BUILD_DATE}'" \
    -o zen-cleaner ./cmd/zen-cleaner

# Runtime stage - use scratch (empty) base for minimal size
# The binary is statically linked (CGO_ENABLED=0), so no libc needed
FROM scratch

# Copy CA certificates from Alpine for HTTPS/TLS support (needed for Kubernetes API)
# This is much smaller than the full Alpine base (~200KB vs 8MB)
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

# Copy binary
COPY --from=builder /build/zen-cleaner /zen-cleaner

# Run as a non-root user (scratch has no user database; numeric ID required).
# The in-cluster Helm/securityContext also enforces runAsNonRoot — this makes
# the image safe by default even when run bare.
USER 65532:65532

EXPOSE 8080

ENTRYPOINT ["/zen-cleaner"]

