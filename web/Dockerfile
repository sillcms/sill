# syntax=docker/dockerfile:1

FROM oven/bun:1.5@sha256:01967713f1169462f5d7a800801b3371a1061262bb44b9425a9049cee5d8eed8 AS build
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY . .
# Image resizing is allowed only for media hosts fixed at build time.
ARG CMS_MEDIA_URL
ARG MEDIA_PUBLIC_URL
ARG MEDIA_S3_PREFIX
# astro.config.mjs reads SITE_URL at build time for the canonical site address.
ARG SITE_URL
ENV OUTPUT=server CMS_MEDIA_URL=$CMS_MEDIA_URL MEDIA_PUBLIC_URL=$MEDIA_PUBLIC_URL MEDIA_S3_PREFIX=$MEDIA_S3_PREFIX SITE_URL=$SITE_URL
RUN bun run build

FROM oven/bun:1.5@sha256:01967713f1169462f5d7a800801b3371a1061262bb44b9425a9049cee5d8eed8 AS deps
WORKDIR /app
COPY package.json bun.lock ./
# Only a static build runs Pagefind, and its program adds over 50 MB.
RUN bun install --frozen-lockfile --production && rm -rf node_modules/pagefind node_modules/@pagefind

FROM node:24-alpine@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54 AS runtime
ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=4321
WORKDIR /app
RUN addgroup -S astro && adduser -S astro -G astro
COPY --from=deps --chown=astro:astro /app/node_modules ./node_modules
COPY --from=build --chown=astro:astro /app/dist ./dist
COPY --from=build --chown=astro:astro /app/start.mjs /app/aipolicy-env.mjs ./
USER astro
EXPOSE 4321
CMD ["node", "start.mjs"]
