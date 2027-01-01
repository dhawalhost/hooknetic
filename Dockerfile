FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Set this for copies you give to self-hosting customers, so that they need a licence key.
ARG LICENSE_PUBLIC_KEY=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X github.com/dhawalhost/hookento/internal/license.PublicKey=$LICENSE_PUBLIC_KEY" -o /hookento ./cmd/server

FROM gcr.io/distroless/static:nonroot
COPY --from=build /hookento /hookento
EXPOSE 8080
ENTRYPOINT ["/hookento"]
