FROM golang:1.27.4-alpine3.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /meet ./cmd/meet

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /meet /meet
EXPOSE 8080
ENTRYPOINT ["/meet"]
