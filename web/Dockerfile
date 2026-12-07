# Runs Astro in server-rendered development mode for the host-agnostic compose
# stack. Wave 2's web task replaces this with the production Node adapter.
FROM oven/bun:1-alpine
WORKDIR /app
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY . .
EXPOSE 4321
ENTRYPOINT ["bun"]
CMD ["run", "dev", "--host", "0.0.0.0"]
