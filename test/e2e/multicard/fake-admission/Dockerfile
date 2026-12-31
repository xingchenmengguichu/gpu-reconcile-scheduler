# Minimal fake admission service for the multi-card kind e2e fixture. It is
# built from the same pinned Go and distroless bases as the repository images
# and is never pushed.
FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build

WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/fake-admission .

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

COPY --from=build /out/fake-admission /usr/local/bin/fake-admission
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/fake-admission"]
