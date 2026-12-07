# syntax=docker/dockerfile:1

FROM oven/bun:1.3 AS build
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY . .
ENV OUTPUT=server
RUN bun run build

FROM node:24-alpine AS runtime
ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=4321
WORKDIR /app
RUN addgroup -S astro && adduser -S astro -G astro
COPY --from=build --chown=astro:astro /app/dist ./dist
COPY --from=build --chown=astro:astro /app/start.mjs /app/aipolicy-env.mjs ./
USER astro
EXPOSE 4321
CMD ["node", "start.mjs"]
