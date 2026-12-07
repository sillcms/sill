# syntax=docker/dockerfile:1

FROM oven/bun:1.3 AS build
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY . .
# Image resizing is allowed only for media hosts fixed at build time.
ARG CMS_MEDIA_URL
ARG MEDIA_PUBLIC_URL
ENV OUTPUT=server CMS_MEDIA_URL=$CMS_MEDIA_URL MEDIA_PUBLIC_URL=$MEDIA_PUBLIC_URL
RUN bun run build

FROM oven/bun:1.3 AS deps
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile --production

FROM node:24-alpine AS runtime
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
