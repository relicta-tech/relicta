# Stage 1: Build the Vue frontend
FROM node:22-alpine@sha256:83d923b3c7447fd998cbada9d918d67f64efc7375a104f4ce681f0e8cd496400 AS builder

WORKDIR /app

# Install dependencies first (cache layer)
COPY package.json package-lock.json ./
RUN npm ci

# Copy source and build
COPY . .

# VITE_API_URL can be overridden at build time
ARG VITE_API_URL=""
ENV VITE_API_URL=${VITE_API_URL}

RUN npm run build

# Stage 2: Serve with nginx
FROM nginx:1.30-alpine@sha256:83cc137be6094da4a311e2882a048eb15d463ff06250f4c05dd611d27468bdce

LABEL org.opencontainers.image.title="Relicta dashboard"
LABEL org.opencontainers.image.description="Relicta web dashboard served by nginx"
LABEL org.opencontainers.image.vendor="Relicta Team"
LABEL org.opencontainers.image.authors="Relicta Team"
LABEL org.opencontainers.image.source="https://github.com/relicta-tech/relicta"

# Copy custom nginx config
COPY docker/nginx.conf /etc/nginx/conf.d/default.conf

# Copy built frontend
COPY --from=builder /app/dist /usr/share/nginx/html

# Take the image's packages to the branch's current fixes (the published
# image can lag the repository), then run as non-root. This makes the build
# depend on the day it runs: the digest pins the base image, not the
# packages apk installs on top of it.
RUN apk upgrade --no-cache && \
    chown -R nginx:nginx /usr/share/nginx/html && \
    chown -R nginx:nginx /var/cache/nginx && \
    chown -R nginx:nginx /var/log/nginx && \
    touch /var/run/nginx.pid && \
    chown -R nginx:nginx /var/run/nginx.pid

USER nginx

EXPOSE 80

# 127.0.0.1, not localhost: busybox wget resolves localhost to ::1 first, and
# nginx.conf listens on IPv4 only, so the check always failed and the
# container was never healthy.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://127.0.0.1/nginx-health || exit 1

CMD ["nginx", "-g", "daemon off;"]
