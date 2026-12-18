# syntax=docker/dockerfile:1

FROM oven/bun:1.3@sha256:e10577f0db68676a7024391c6e5cb4b879ebd17188ab750cf10024a6d700e5c4 AS build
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

FROM oven/bun:1.3@sha256:e10577f0db68676a7024391c6e5cb4b879ebd17188ab750cf10024a6d700e5c4 AS deps
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile --production

FROM node:25-alpine@sha256:bdf2cca6fe3dabd014ea60163eca3f0f7015fbd5c7ee1b0e9ccb4ced6eb02ef4 AS runtime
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
