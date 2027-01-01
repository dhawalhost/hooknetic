FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /hookento ./cmd

FROM gcr.io/distroless/static:nonroot
COPY --from=build /hookento /hookento
EXPOSE 8080
ENTRYPOINT ["/hookento"]
