FROM node:24 AS ui
WORKDIR /ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci
COPY ui ./
RUN npm run build

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -o /out/ ./cmd/...

# One image for all programs; the control plane starts the app with its own entrypoint.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/controlplane /out/experiment /out/meshedapp /
COPY --from=ui /ui/dist /ui
ENV UI_DIR=/ui
ENTRYPOINT ["/controlplane"]
