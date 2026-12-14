FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /shiplog ./cmd/shiplog

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /shiplog /shiplog
EXPOSE 8080
ENTRYPOINT ["/shiplog", "serve"]
